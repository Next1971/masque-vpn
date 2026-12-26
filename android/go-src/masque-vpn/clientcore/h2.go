package clientcore

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"golang.org/x/net/http2/hpack"
)

// A small HTTP/2 client for the one long-lived CONNECT-IP stream of a TCP
// session. It exists because x/net/http2 only accepts a *crypto/tls.Conn,
// and the TCP path handshakes with uTLS to send a browser's ClientHello.
// It implements what that stream needs: the preface and SETTINGS, HEADERS
// with HPACK, DATA with flow control in both directions, PING,
// WINDOW_UPDATE, RST_STREAM and GOAWAY. Push is refused by SETTINGS;
// priorities are ignored.

// Frame types and flags of RFC 9113.
const (
	h2FrameData         = 0x0
	h2FrameHeaders      = 0x1
	h2FramePriority     = 0x2
	h2FrameRSTStream    = 0x3
	h2FrameSettings     = 0x4
	h2FramePing         = 0x6
	h2FrameGoAway       = 0x7
	h2FrameWindowUpdate = 0x8
	h2FrameContinuation = 0x9

	h2FlagEndStream  = 0x1
	h2FlagAck        = 0x1
	h2FlagEndHeaders = 0x4
	h2FlagPadded     = 0x8
)

const (
	h2SettingHeaderTableSize      = 0x1
	h2SettingEnablePush           = 0x2
	h2SettingMaxConcurrentStreams = 0x3
	h2SettingInitialWindowSize    = 0x4
	h2SettingMaxFrameSize         = 0x5
	h2SettingMaxHeaderListSize    = 0x6

	h2DefaultWindow = 65535
	h2DefaultFrame  = 16384
	// h2MaxWindow is the receive window offered. Tunnel packets are small
	// and frequent; what is received is still acknowledged, in steps.
	h2MaxWindow      = 1 << 30
	h2WindowUpdateAt = 1 << 22
	h2HeaderMaxBytes = 1 << 20
	h2FrameLimit     = 1 << 20
	h2Preface        = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
)

var errH2Closed = errors.New("http2: stream closed")

// h2Flow is a send window. changed is closed and replaced whenever n grows,
// so a waiter can select on it together with other events.
type h2Flow struct {
	n       int32
	changed chan struct{}
}

func newH2Flow(n int32) h2Flow { return h2Flow{n: n, changed: make(chan struct{})} }

// grow adds to the window and wakes the waiters.
func (f *h2Flow) grow(n int32) {
	f.n += n
	close(f.changed)
	f.changed = make(chan struct{})
}

// h2Conn multiplexes streams over one TLS connection.
type h2Conn struct {
	conn net.Conn
	br   *bufio.Reader

	wmu sync.Mutex
	bw  *bufio.Writer

	// omu keeps a stream's HEADERS in the order of its number: the server
	// rejects a lower number after a higher one.
	omu sync.Mutex

	mu             sync.Mutex
	connOut        h2Flow
	streams        map[uint32]*h2Stream
	nextID         uint32
	peerMaxFrame   int
	peerInitWindow int32
	closed         bool
	closeErr       error
	pings          map[uint64]chan struct{}
	connRecvd      int
	goAway         bool

	dead chan struct{}
}

// h2Stream is one request and its response. Response body chunks arrive on
// in, the response headers on headers, and dead is closed when the stream is
// over for any reason.
type h2Stream struct {
	id      uint32
	c       *h2Conn
	in      chan []byte
	headers chan []hpack.HeaderField
	dead    chan struct{}
	over    sync.Once

	mu         sync.Mutex
	buf        []byte
	err        error
	out        h2Flow
	endSent    bool
	streamRecv int
}

// newH2Conn starts HTTP/2 on an established TLS connection.
func newH2Conn(conn net.Conn) (*h2Conn, error) {
	c := &h2Conn{
		conn:           conn,
		br:             bufio.NewReaderSize(conn, 64<<10),
		bw:             bufio.NewWriterSize(conn, 32<<10),
		streams:        make(map[uint32]*h2Stream),
		nextID:         1,
		peerMaxFrame:   h2DefaultFrame,
		peerInitWindow: h2DefaultWindow,
		pings:          make(map[uint64]chan struct{}),
		dead:           make(chan struct{}),
	}
	c.connOut = newH2Flow(h2DefaultWindow)

	c.wmu.Lock()
	_, err := c.bw.WriteString(h2Preface)
	if err == nil {
		err = c.writeFrame(h2FrameSettings, 0, 0, h2Settings{
			{h2SettingEnablePush, 0},
			{h2SettingHeaderTableSize, 0},
			{h2SettingInitialWindowSize, h2MaxWindow},
			{h2SettingMaxHeaderListSize, h2HeaderMaxBytes},
		}.bytes())
	}
	if err == nil {
		err = c.writeFrame(h2FrameWindowUpdate, 0, 0, h2Increment(h2MaxWindow-h2DefaultWindow))
	}
	if err == nil {
		err = c.bw.Flush()
	}
	c.wmu.Unlock()
	if err != nil {
		conn.Close()
		return nil, err
	}
	go c.readLoop()
	return c, nil
}

// encodeHeaderBlock encodes fields without a dynamic table, so the encoder
// keeps no state that the server's decoder would have to follow.
func encodeHeaderBlock(fields []hpack.HeaderField) ([]byte, error) {
	var block []byte
	enc := hpack.NewEncoder(&byteWriter{&block})
	enc.SetMaxDynamicTableSize(0)
	for _, f := range fields {
		if err := enc.WriteField(f); err != nil {
			return nil, err
		}
	}
	return block, nil
}

type h2Setting struct{ id, value uint32 }

type h2Settings []h2Setting

func (s h2Settings) bytes() []byte {
	b := make([]byte, 0, len(s)*6)
	for _, kv := range s {
		b = binary.BigEndian.AppendUint16(b, uint16(kv.id))
		b = binary.BigEndian.AppendUint32(b, kv.value)
	}
	return b
}

func h2Increment(n int) []byte {
	return binary.BigEndian.AppendUint32(nil, uint32(n)&0x7fffffff)
}

// writeFrame appends a frame to the buffer. The caller holds wmu and flushes.
func (c *h2Conn) writeFrame(typ, flags byte, streamID uint32, payload []byte) error {
	// RFC 9113 section 4.1: length (24 bits), type, flags, reserved bit and
	// stream identifier.
	var hdr [9]byte
	length := len(payload)
	hdr[0], hdr[1], hdr[2] = byte(length>>16), byte(length>>8), byte(length)
	hdr[3] = typ
	hdr[4] = flags
	binary.BigEndian.PutUint32(hdr[5:], streamID&0x7fffffff)
	if _, err := c.bw.Write(hdr[:]); err != nil {
		return err
	}
	_, err := c.bw.Write(payload)
	return err
}

// send writes and flushes one frame.
func (c *h2Conn) send(typ, flags byte, streamID uint32, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := c.writeFrame(typ, flags, streamID, payload); err != nil {
		return err
	}
	return c.bw.Flush()
}

// request sends the headers of a new stream and leaves it open for DATA.
func (c *h2Conn) request(fields []hpack.HeaderField) (*h2Stream, error) {
	c.omu.Lock()
	defer c.omu.Unlock()
	c.mu.Lock()
	closed, err := c.closed, c.closeErr
	c.mu.Unlock()
	if closed {
		return nil, err
	}

	block, err := encodeHeaderBlock(fields)
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	id := c.nextID
	c.nextID += 2
	s := &h2Stream{
		id:      id,
		c:       c,
		in:      make(chan []byte, 64),
		headers: make(chan []hpack.HeaderField, 1),
		dead:    make(chan struct{}),
		out:     newH2Flow(c.peerInitWindow),
	}
	c.streams[id] = s
	c.mu.Unlock()

	if err := c.send(h2FrameHeaders, h2FlagEndHeaders, id, block); err != nil {
		s.fail(err)
		return nil, err
	}
	return s, nil
}

type byteWriter struct{ b *[]byte }

func (w byteWriter) Write(p []byte) (int, error) {
	*w.b = append(*w.b, p...)
	return len(p), nil
}

// status returns the value of :status once the response headers arrived.
func (s *h2Stream) status(ctx context.Context) (string, []hpack.HeaderField, error) {
	select {
	case h := <-s.headers:
		for _, f := range h {
			if f.Name == ":status" {
				return f.Value, h, nil
			}
		}
		return "", h, errors.New("http2: response without :status")
	case <-s.dead:
		s.mu.Lock()
		defer s.mu.Unlock()
		return "", nil, s.err
	case <-ctx.Done():
		return "", nil, ctx.Err()
	}
}

// Read returns body bytes of the response. It ends with io.EOF after the
// server's END_STREAM, or with the stream's error.
func (s *h2Stream) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.buf) > 0 {
			n := copy(p, s.buf)
			s.buf = s.buf[n:]
			s.mu.Unlock()
			return n, nil
		}
		s.mu.Unlock()
		// What arrived before the end is returned first: DATA frames may
		// already be queued when the stream's end is seen.
		select {
		case b := <-s.in:
			s.mu.Lock()
			s.buf = b
			s.mu.Unlock()
			continue
		default:
		}
		s.mu.Lock()
		err := s.err
		s.mu.Unlock()
		if err != nil {
			return 0, err
		}
		select {
		case b := <-s.in:
			s.mu.Lock()
			s.buf = b
			s.mu.Unlock()
		case <-s.dead:
		}
	}
}

// Write sends p as DATA frames, blocking on flow control.
func (s *h2Stream) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		n, err := s.c.reserve(s, len(p))
		if err != nil {
			s.mu.Lock()
			s.err = err
			s.mu.Unlock()
			return total, err
		}
		if err := s.c.send(h2FrameData, 0, s.id, p[:n]); err != nil {
			s.fail(err)
			return total, err
		}
		p = p[n:]
		total += n
	}
	return total, nil
}

// CloseWrite ends the request body with an empty DATA frame.
func (s *h2Stream) CloseWrite() error {
	s.mu.Lock()
	sent := s.endSent
	s.endSent = true
	s.mu.Unlock()
	if sent {
		return nil
	}
	if err := s.c.send(h2FrameData, h2FlagEndStream, s.id, nil); err != nil {
		s.fail(err)
		return err
	}
	return nil
}

// Close resets the stream.
func (s *h2Stream) Close() error {
	s.c.send(h2FrameRSTStream, 0, s.id, binary.BigEndian.AppendUint32(nil, 8)) // CANCEL
	s.fail(errH2Closed)
	return nil
}

func (s *h2Stream) fail(err error) {
	s.over.Do(func() {
		s.mu.Lock()
		if s.err == nil {
			s.err = err
		}
		s.mu.Unlock()
		close(s.dead)
		s.c.remove(s)
	})
}

// endIncoming is the server's END_STREAM or a final response.
func (s *h2Stream) endIncoming() {
	s.over.Do(func() {
		s.mu.Lock()
		if s.err == nil {
			s.err = io.EOF
		}
		s.mu.Unlock()
		close(s.dead)
		s.c.remove(s)
	})
}

func (c *h2Conn) remove(s *h2Stream) {
	c.mu.Lock()
	delete(c.streams, s.id)
	c.mu.Unlock()
}

// reserve takes up to max bytes from the stream's and the connection's send
// windows, waiting until some are available.
func (c *h2Conn) reserve(s *h2Stream, max int) (int, error) {
	for {
		c.mu.Lock()
		if c.closed {
			err := c.closeErr
			c.mu.Unlock()
			return 0, err
		}
		s.mu.Lock()
		n := min(max, int(s.out.n), int(c.connOut.n))
		if n > 0 {
			s.out.n -= int32(n)
			c.connOut.n -= int32(n)
		}
		streamChanged, connChanged := s.out.changed, c.connOut.changed
		s.mu.Unlock()
		c.mu.Unlock()
		if n > 0 {
			return n, nil
		}
		select {
		case <-s.dead:
			return 0, errH2Closed
		default:
		}
		select {
		case <-streamChanged:
		case <-connChanged:
		case <-s.dead:
			return 0, errH2Closed
		case <-c.dead:
			return 0, errH2ConnClosed
		}
	}
}

var errH2ConnClosed = errors.New("http2: connection closed")

// Ping measures the round trip of an HTTP/2 PING.
func (c *h2Conn) Ping(ctx context.Context) error {
	var payload [8]byte
	if _, err := rand.Read(payload[:]); err != nil {
		return err
	}
	key := binary.BigEndian.Uint64(payload[:])
	ch := make(chan struct{})
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		return err
	}
	c.pings[key] = ch
	c.mu.Unlock()
	if err := c.send(h2FramePing, 0, 0, payload[:]); err != nil {
		c.mu.Lock()
		delete(c.pings, key)
		c.mu.Unlock()
		return err
	}
	select {
	case <-ch:
		return nil
	case <-c.dead:
		return errH2ConnClosed
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pings, key)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// Close ends the connection and fails its streams.
func (c *h2Conn) Close() error {
	c.close(errors.New("http2: connection closed by the client"))
	return nil
}

func (c *h2Conn) close(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed, c.closeErr = true, err
	streams := make([]*h2Stream, 0, len(c.streams))
	for _, s := range c.streams {
		streams = append(streams, s)
	}
	pings := c.pings
	c.pings = make(map[uint64]chan struct{})
	close(c.dead)
	c.mu.Unlock()
	for _, s := range streams {
		s.fail(err)
	}
	for _, ch := range pings {
		close(ch)
	}
	c.conn.Close()
}

func (c *h2Conn) readLoop() {
	err := c.readFrames()
	if err == nil {
		err = io.EOF
	}
	c.close(fmt.Errorf("http2: %w", err))
}

func (c *h2Conn) stream(id uint32) *h2Stream {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.streams[id]
}

// readFrame reads one frame from the connection.
func (c *h2Conn) readFrame() (typ, flags byte, id uint32, payload []byte, err error) {
	var hdr [9]byte
	if _, err = io.ReadFull(c.br, hdr[:]); err != nil {
		return
	}
	length := int(hdr[0])<<16 | int(hdr[1])<<8 | int(hdr[2])
	if length > h2FrameLimit {
		err = fmt.Errorf("frame of %d bytes exceeds the limit", length)
		return
	}
	payload = make([]byte, length)
	if _, err = io.ReadFull(c.br, payload); err != nil {
		return
	}
	return hdr[3], hdr[4], binary.BigEndian.Uint32(hdr[5:]) & 0x7fffffff, payload, nil
}

func (c *h2Conn) readFrames() error {
	dec := hpack.NewDecoder(h2HeaderMaxBytes, nil)
	dec.SetMaxStringLength(h2HeaderMaxBytes)
	for {
		typ, flags, id, payload, err := c.readFrame()
		if err != nil {
			return err
		}
		switch typ {
		case h2FrameSettings:
			if err := c.handleSettings(flags, id, payload); err != nil {
				return err
			}
		case h2FrameWindowUpdate:
			if len(payload) != 4 {
				return errors.New("bad WINDOW_UPDATE")
			}
			n := int32(binary.BigEndian.Uint32(payload) & 0x7fffffff)
			c.mu.Lock()
			if id == 0 {
				c.connOut.grow(n)
			} else if s := c.streams[id]; s != nil {
				s.mu.Lock()
				s.out.grow(n)
				s.mu.Unlock()
			}
			c.mu.Unlock()
		case h2FrameData:
			if err := c.handleData(flags, id, payload); err != nil {
				return err
			}
		case h2FrameHeaders, h2FrameContinuation:
			if err := c.handleHeaders(typ, flags, id, payload, dec); err != nil {
				return err
			}
		case h2FrameRSTStream:
			if s := c.stream(id); s != nil && len(payload) == 4 {
				s.fail(fmt.Errorf("stream reset by the server (0x%x)", binary.BigEndian.Uint32(payload)))
			}
		case h2FrameGoAway:
			c.mu.Lock()
			c.goAway = true
			c.mu.Unlock()
		case h2FramePing:
			if flags&h2FlagAck != 0 {
				if len(payload) == 8 {
					c.mu.Lock()
					if ch := c.pings[binary.BigEndian.Uint64(payload)]; ch != nil {
						delete(c.pings, binary.BigEndian.Uint64(payload))
						close(ch)
					}
					c.mu.Unlock()
				}
			} else if len(payload) == 8 {
				if err := c.send(h2FramePing, h2FlagAck, 0, payload); err != nil {
					return err
				}
			}
		case h2FramePriority:
			// ignored
		}
	}
}

func (c *h2Conn) handleSettings(flags byte, id uint32, p []byte) error {
	if flags&h2FlagAck != 0 {
		return nil
	}
	if id != 0 || len(p)%6 != 0 {
		return errors.New("bad SETTINGS")
	}
	init := int32(-1)
	for len(p) > 0 {
		setting := binary.BigEndian.Uint16(p)
		value := binary.BigEndian.Uint32(p[2:])
		switch setting {
		case h2SettingMaxFrameSize:
			if value < h2DefaultFrame || value > 1<<24-1 {
				return errors.New("bad SETTINGS_MAX_FRAME_SIZE")
			}
			c.mu.Lock()
			c.peerMaxFrame = int(value)
			c.mu.Unlock()
		case h2SettingInitialWindowSize:
			if value > h2MaxWindow {
				return errors.New("SETTINGS_INITIAL_WINDOW_SIZE too large")
			}
			init = int32(value)
		}
		p = p[6:]
	}
	if init >= 0 {
		c.mu.Lock()
		delta := init - c.peerInitWindow
		c.peerInitWindow = init
		for _, s := range c.streams {
			s.mu.Lock()
			s.out.grow(delta)
			s.mu.Unlock()
		}
		c.mu.Unlock()
	}
	return c.send(h2FrameSettings, h2FlagAck, 0, nil)
}

func (c *h2Conn) handleData(flags byte, id uint32, p []byte) error {
	s := c.stream(id)
	if s == nil || s.overDone() {
		// Unknown or finished stream. The bytes count against the
		// connection window all the same.
		return c.acknowledge(0, len(p))
	}
	if flags&h2FlagPadded != 0 {
		if len(p) == 0 || int(p[0])+1 > len(p) {
			return errors.New("bad padding")
		}
		p = p[1 : len(p)-int(p[0])]
	}
	if err := c.acknowledge(s.id, len(p)); err != nil {
		return err
	}
	if len(p) > 0 {
		// Blocks while the stream is not being read: TCP flow control then
		// stops the server, as it would with any stream.
		select {
		case s.in <- p:
		case <-s.dead:
			return nil
		}
	}
	if flags&h2FlagEndStream != 0 {
		s.endIncoming()
	}
	return nil
}

// acknowledge counts received bytes and sends WINDOW_UPDATEs in steps.
func (c *h2Conn) acknowledge(streamID uint32, n int) error {
	var updates [][2]uint32
	c.mu.Lock()
	c.connRecvd += n
	if c.connRecvd >= h2WindowUpdateAt {
		updates = append(updates, [2]uint32{0, uint32(c.connRecvd)})
		c.connRecvd = 0
	}
	if streamID != 0 {
		if s := c.streams[streamID]; s != nil {
			s.streamRecv += n
			if s.streamRecv >= h2WindowUpdateAt {
				updates = append(updates, [2]uint32{streamID, uint32(s.streamRecv)})
				s.streamRecv = 0
			}
		}
	}
	c.mu.Unlock()
	for _, u := range updates {
		if err := c.send(h2FrameWindowUpdate, 0, u[0], h2Increment(int(u[1]))); err != nil {
			return err
		}
	}
	return nil
}

func (s *h2Stream) overDone() bool {
	select {
	case <-s.dead:
		return true
	default:
		return false
	}
}

// readHeaderBlock collects HEADERS and its CONTINUATION frames.
func (c *h2Conn) readHeaderBlock(first []byte, endHeaders bool) ([]byte, error) {
	block := append([]byte(nil), first...)
	for !endHeaders {
		typ, flags, id, payload, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		if typ != h2FrameContinuation {
			return nil, errors.New("expected CONTINUATION")
		}
		_ = id
		block = append(block, payload...)
		endHeaders = flags&h2FlagEndHeaders != 0
	}
	return block, nil
}

// handleHeaders decodes one header block and hands it to the stream.
func (c *h2Conn) handleHeaders(typ, flags byte, id uint32, payload []byte, dec *hpack.Decoder) error {
	if typ == h2FrameContinuation {
		return errors.New("unexpected CONTINUATION")
	}
	if flags&h2FlagPadded != 0 {
		if len(payload) == 0 || int(payload[0])+1 > len(payload) {
			return errors.New("bad padding")
		}
		payload = payload[1 : len(payload)-int(payload[0])]
	}
	if flags&0x20 != 0 { // PRIORITY: five bytes to skip
		if len(payload) < 5 {
			return errors.New("bad HEADERS")
		}
		payload = payload[5:]
	}
	block, err := c.readHeaderBlock(payload, flags&h2FlagEndHeaders != 0)
	if err != nil {
		return err
	}
	var fields []hpack.HeaderField
	dec.SetEmitFunc(func(f hpack.HeaderField) { fields = append(fields, f) })
	if _, err := dec.Write(block); err != nil {
		return err
	}
	if err := dec.Close(); err != nil {
		return fmt.Errorf("hpack: %w", err)
	}
	s := c.stream(id)
	if s == nil || s.overDone() {
		return nil
	}
	// The first block carries the response status; later ones are trailers.
	select {
	case s.headers <- fields:
	default:
	}
	if flags&h2FlagEndStream != 0 {
		s.endIncoming()
	}
	return nil
}
