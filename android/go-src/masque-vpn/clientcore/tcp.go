package clientcore

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	connectip "github.com/quic-go/connect-ip-go"
	"golang.org/x/net/http2"
	"golang.zx2c4.com/wireguard/tun"
)

const tcpHandshakeTimeout = 20 * time.Second

// tcpIP is the HTTP/2 CONNECT-IP packet pipe used when the app selects TCP.
type tcpIP struct {
	body       io.ReadCloser
	pw         *io.PipeWriter
	bw         *bufio.Writer
	tcp        net.Conn
	mu         sync.Mutex
	wmu        sync.Mutex
	pkts       chan []byte
	done       chan struct{}
	ready      chan struct{}
	readyOnce  sync.Once
	closeOnce  sync.Once
	err        error
	gotAssign  bool
	gotRoutes  bool
	assigned   []netip.Prefix
	routes     []connectip.IPRoute
	h2         *http2.ClientConn
	rttNS      atomic.Int64
	pingFails  atomic.Int32
	pingLogged atomic.Bool
	// cancelReq ends the CONNECT stream. It is not the dial context:
	// that context is cancelled as soon as Dial returns.
	cancelReq context.CancelFunc
}

// connectTCP opens HTTP/2 CONNECT-IP over TCP on the profile ports (server
// port, then alt_port): the first address whose TLS handshake completes.
func connectTCP(ctx context.Context, p *Profile, dev tun.Device) (*Session, error) {
	addrs, err := resolveDialAddrsCtx(ctx, p.Server, p.AltPort)
	if err != nil {
		return nil, err
	}
	tlsConf, err := buildTLSConfig(p)
	if err != nil {
		return nil, err
	}
	link, err := dialTCP(ctx, p, addrs, tlsConf)
	if err != nil {
		return nil, err
	}
	return link.session(ctx, p, dev)
}

// dialTCP is the TCP attempt of the connection race: the first address
// (profile port, then alt_port) that completes its TLS handshake.
func dialTCP(ctx context.Context, p *Profile, addrs []*net.UDPAddr, tlsConf *tls.Config) (transport, error) {
	var errs []error
	for _, addr := range addrs {
		link, err := openTCPLink(ctx, p, tlsConf, addr.String(), nil)
		if err == nil {
			return link, nil
		}
		log.Printf("tcp %s: %v", addr, err)
		errs = append(errs, fmt.Errorf("%s: %w", addr, err))
		if ctx.Err() != nil {
			break
		}
	}
	if len(errs) == 0 {
		return nil, fmt.Errorf("tcp connect-ip: no address for %s", p.Server)
	}
	return nil, errors.Join(errs...)
}

// tcpLink is a TCP connection past its TLS handshake, with HTTP/2 set up.
type tcpLink struct {
	conn net.Conn
	tc   *tls.Conn
	h2   *http2.ClientConn
	addr string
}

// openTCPLink connects to dialAddr and runs the TLS handshake. A server that
// rejects the ECH config gets a second connection without it; that is not
// possible on raw, a socket opened by someone else (iOS).
func openTCPLink(ctx context.Context, p *Profile, tlsConf *tls.Config, dialAddr string, raw net.Conn) (*tcpLink, error) {
	link, err := handshakeTCP(ctx, p, tlsConf, dialAddr, raw)
	if echRejected(err) && raw == nil && hasECH(tlsConf) {
		log.Print(echRejectedLog)
		link, err = handshakeTCP(ctx, p, withoutECH(tlsConf), dialAddr, nil)
	}
	return link, err
}

func handshakeTCP(ctx context.Context, p *Profile, tlsConf *tls.Config, dialAddr string, raw net.Conn) (*tcpLink, error) {
	conf := tlsConf.Clone()
	conf.NextProtos = []string{"h2"}

	conn := raw
	if conn == nil {
		dialer := net.Dialer{Timeout: tcpHandshakeTimeout}
		opened, err := dialer.DialContext(ctx, "tcp", dialAddr)
		if err != nil {
			return nil, fmt.Errorf("tcp dial %s: %w", dialAddr, err)
		}
		conn = opened
	}
	if err := conn.SetDeadline(time.Now().Add(tcpHandshakeTimeout)); err != nil {
		conn.Close()
		return nil, err
	}

	tc := tls.Client(conn, conf)
	if err := tc.HandshakeContext(ctx); err != nil {
		conn.Close()
		return nil, fmt.Errorf("tcp tls: %w", err)
	}

	h2conn, err := (&http2.Transport{}).NewClientConn(tc)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("http2 conn: %w", err)
	}
	return &tcpLink{conn: conn, tc: tc, h2: h2conn, addr: dialAddr}, nil
}

// abort closes the link without opening a session (a lost race).
func (l *tcpLink) abort() { _ = l.conn.Close() }

// session opens the HTTP/2 CONNECT-IP call on the link.
func (l *tcpLink) session(ctx context.Context, p *Profile, dev tun.Device) (*Session, error) {
	conn, h2conn, dialAddr := l.conn, l.h2, l.addr

	// Dial cancels ctx as soon as it returns. The CONNECT stream must not
	// be bound to that ctx: a plain select races when both channels are
	// ready and picking ctx.Done sends RST_STREAM CANCEL on a session that
	// just finished the handshake. Abort only if the dial is still in progress.
	reqCtx, reqCancel := context.WithCancel(context.Background())
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-stopWatch:
			return
		case <-ctx.Done():
		}
		select {
		case <-stopWatch:
		default:
			reqCancel()
		}
	}()
	disarm := false
	defer func() {
		if !disarm {
			close(stopWatch)
			reqCancel()
		}
	}()

	pr, pw := io.Pipe()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodConnect, "https://"+p.ServerName+"/vpn", pr)
	if err != nil {
		pw.Close()
		conn.Close()
		return nil, err
	}
	req.ContentLength = -1
	req.Header[":protocol"] = []string{"connect-ip"}
	req.Header.Set("Capsule-Protocol", "?1")

	resp, err := h2conn.RoundTrip(req)
	if err != nil {
		pw.Close()
		conn.Close()
		return nil, fmt.Errorf("tcp connect-ip: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		pw.Close()
		conn.Close()
		return nil, fmt.Errorf("tcp connect-ip status %d", resp.StatusCode)
	}

	ip := &tcpIP{
		body:      resp.Body,
		pw:        pw,
		bw:        bufio.NewWriter(pw),
		tcp:       conn,
		h2:        h2conn,
		pkts:      make(chan []byte, 32),
		done:      make(chan struct{}),
		ready:     make(chan struct{}),
		cancelReq: reqCancel,
	}
	go ip.readLoop()

	select {
	case <-ip.ready:
	case <-ctx.Done():
		ip.Close()
		return nil, ctx.Err()
	case <-time.After(tcpHandshakeTimeout):
		ip.Close()
		return nil, fmt.Errorf("tcp connect-ip: no address assignment from %s", dialAddr)
	}
	_ = conn.SetDeadline(time.Time{})

	ip.mu.Lock()
	assigned := append([]netip.Prefix(nil), ip.assigned...)
	routes := append([]connectip.IPRoute(nil), ip.routes...)
	dialErr := ip.err
	ip.mu.Unlock()
	if dialErr != nil && len(assigned) == 0 {
		ip.Close()
		return nil, fmt.Errorf("tcp connect-ip: %w", dialErr)
	}
	if len(assigned) == 0 {
		ip.Close()
		return nil, fmt.Errorf("tcp connect-ip: server assigned no prefixes")
	}
	log.Printf("CONNECT-IP session established via tcp %s, prefixes %v", dialAddr, assigned)
	if l.tc.ConnectionState().ECHAccepted {
		log.Print("ECH accepted: the server name is encrypted in the ClientHello")
	}
	go ip.loopRTT()
	close(stopWatch)
	disarm = true

	native, _ := conn.(*net.TCPConn)
	return &Session{
		tcpConn:          native,
		ipconn:           ip,
		dev:              dev,
		AssignedPrefixes: assigned,
		Routes:           routes,
		DialAddr:         dialAddr,
		done:             make(chan struct{}),
	}, nil
}

func (c *tcpIP) signalReady() {
	c.mu.Lock()
	ready := c.gotAssign && c.gotRoutes
	c.mu.Unlock()
	if ready {
		c.readyOnce.Do(func() { close(c.ready) })
	}
}

func (c *tcpIP) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.readyOnce.Do(func() { close(c.ready) })
}

func (c *tcpIP) readLoop() {
	defer close(c.pkts)
	br := bufio.NewReader(c.body)
	for {
		typ, val, err := readCapsule(br)
		if err != nil {
			c.fail(err)
			return
		}
		switch typ {
		case capsuleDatagram:
			pkt, err := parseDatagram(val)
			if err != nil {
				c.fail(err)
				return
			}
			if pkt == nil {
				continue
			}
			select {
			case <-c.done:
				return
			case c.pkts <- pkt:
			}
		case capsuleAddressAssign:
			pfx, err := parseAddressAssign(val)
			if err != nil {
				c.fail(err)
				return
			}
			c.mu.Lock()
			c.assigned = pfx
			c.gotAssign = len(pfx) > 0
			c.mu.Unlock()
			c.signalReady()
		case capsuleRouteAdvertisement:
			rts, err := parseRouteAdvertisement(val)
			if err != nil {
				c.fail(err)
				return
			}
			out := make([]connectip.IPRoute, len(rts))
			for i, rt := range rts {
				out[i] = connectip.IPRoute{StartIP: rt.Start, EndIP: rt.End, IPProtocol: rt.IPProtocol}
			}
			c.mu.Lock()
			c.routes = out
			c.gotRoutes = true
			c.mu.Unlock()
			c.signalReady()
		}
	}
}

func (c *tcpIP) ReadPacket(buf []byte) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	case pkt, ok := <-c.pkts:
		if !ok {
			return 0, io.EOF
		}
		if len(pkt) > len(buf) {
			return 0, fmt.Errorf("packet %d exceeds buffer %d", len(pkt), len(buf))
		}
		return copy(buf, pkt), nil
	}
}

func (c *tcpIP) WritePacket(pkt []byte) ([]byte, error) {
	frame := appendDatagram(pkt)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.bw.Write(frame); err != nil {
		return nil, err
	}
	if err := c.bw.Flush(); err != nil {
		return nil, err
	}
	return nil, nil
}

func (c *tcpIP) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		c.readyOnce.Do(func() { close(c.ready) })
		if c.cancelReq != nil {
			c.cancelReq()
		}
		if c.pw != nil {
			_ = c.pw.Close()
		}
		if c.body != nil {
			_ = c.body.Close()
		}
		if c.tcp != nil {
			_ = c.tcp.Close()
		}
	})
	return nil
}

const (
	// The first sample is taken at once; the next ones come at intervals
	// drawn from tcpMinPingInterval..tcpMaxPingInterval. A PING every second
	// was a cadence no browser has.
	// Dead TCP stays open at the socket until something writes. A run of
	// failed PINGs is the signal to drop the session so Pump dials again.
	tcpPingFailLimit = 3
)

// loopRTT samples HTTP/2 PING so the UI can show a ping while QUIC stats
// are absent, and keeps the connection from idling out. It stops when the
// session closes.
func (c *tcpIP) loopRTT() {
	c.sampleRTT()
	for {
		sleep := time.NewTimer(jitteredPingInterval())
		select {
		case <-c.done:
			sleep.Stop()
			return
		case <-sleep.C:
		}
		c.sampleRTT()
		select {
		case <-c.done:
			return
		default:
		}
	}
}

func (c *tcpIP) sampleRTT() {
	if c.h2 == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go func() {
		select {
		case <-c.done:
			cancel()
		case <-ctx.Done():
		}
	}()
	start := time.Now()
	if err := c.h2.Ping(ctx); err != nil {
		select {
		case <-c.done:
			return
		default:
		}
		n := c.pingFails.Add(1)
		if c.pingLogged.CompareAndSwap(false, true) {
			log.Printf("tcp ping: %v", err)
		}
		if n >= tcpPingFailLimit {
			log.Printf("tcp path silent (%d ping failures); reconnecting", n)
			c.Close()
		}
		return
	}
	c.pingFails.Store(0)
	c.pingLogged.Store(false)
	c.noteRTT(time.Since(start))
}

func (c *tcpIP) noteRTT(sample time.Duration) {
	if sample < time.Millisecond {
		sample = time.Millisecond
	}
	for {
		prev := c.rttNS.Load()
		next := int64(sample)
		if prev > 0 {
			next = (7*prev + int64(sample)) / 8
			if next < int64(time.Millisecond) {
				next = int64(time.Millisecond)
			}
		}
		if c.rttNS.CompareAndSwap(prev, next) {
			if prev == 0 {
				log.Printf("tcp rtt %d ms", time.Duration(next).Milliseconds())
			}
			return
		}
	}
}

func (c *tcpIP) rtt() time.Duration {
	if c == nil {
		return 0
	}
	return time.Duration(c.rttNS.Load())
}
