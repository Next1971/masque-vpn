// Package mobile is a gomobile bridge between the shared clientcore and
// Android / iOS wrappers.
package mobile

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Next1971/masque-vpn/clientcore"
	"golang.zx2c4.com/wireguard/tun"
)

// Config holds connection parameters passed from Java/Swift.
type Config struct {
	Server     string
	ServerName string
	CAPath     string
	CertPath   string
	KeyPath    string
	// ECHPath is an optional file holding the server's ECHConfigList as
	// base64 ("" = no ECH).
	ECHPath string
	MTU     int
	// AltPort is an optional second UDP port on the same host (0 = single port).
	AltPort int
	// HopPorts is an optional port range "FIRST-LAST" on the same host that
	// the server redirects to its port ("" = none).
	HopPorts string
	// BindInterface is the OS interface name for the QUIC UDP socket (iOS).
	BindInterface string
	// Lookup is how the server's name is resolved: "doh" (also empty) or
	// "system".
	Lookup string
	// Transport is "auto" (empty), "udp", or "tcp". It is an app setting, not a
	// profile field: the same certificate and server address are used.
	Transport string
}

// Callback provides status/error notifications to Java.
type Callback interface {
	OnStatus(msg string)
	OnError(msg string)
}

// Tunnel represents an active session plus a long-lived TUN.
// QUIC/CONNECT-IP may be replaced on failure; the TUN fd is not.
type Tunnel struct {
	mu         sync.Mutex
	sess       *clientcore.Session
	prof       *clientcore.Profile
	ctx        context.Context
	cancel     context.CancelFunc
	cb         Callback
	lastAddr   string
	lastBits   int
	lastAddrV6 string
	started    bool
	stopped    bool
	bridge     *bridgeTUN
	pipe       *DatagramPipe
	stream     *StreamPipe
	pump       *clientcore.Pump
	plan       clientcore.RecoverPlan
	dataWatch  bool
}

// AssignedAddr returns the server-assigned IPv4/IPv6 address (without prefix
// length), e.g. "10.8.0.253". Empty if no address was assigned. Used by the
// Android wrapper to configure the VpnService TUN with the correct address
// BEFORE establishing the interface (two-phase flow).
func (t *Tunnel) AssignedAddr() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess != nil {
		if p, ok := firstPrefix(t.sess.AssignedPrefixes, false); ok {
			return p.Addr().String()
		}
	}
	return t.lastAddr
}

// AssignedPrefixLen returns the prefix length of the first assigned IPv4 prefix
// (e.g. 32 for a /32 host route). Returns 0 if none.
func (t *Tunnel) AssignedPrefixLen() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess != nil {
		if p, ok := firstPrefix(t.sess.AssignedPrefixes, false); ok {
			return p.Bits()
		}
	}
	return t.lastBits
}

// AssignedAddrV6 is the server-assigned IPv6 address without prefix length.
func (t *Tunnel) AssignedAddrV6() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess != nil {
		if p, ok := firstPrefix(t.sess.AssignedPrefixes, true); ok {
			return p.Addr().String()
		}
	}
	return t.lastAddrV6
}

// UDPFd is the QUIC UDP socket. Android must protect() it and bind it to the
// current underlying network so Wi-Fi→LTE does not leave the socket on a dead path.
func (t *Tunnel) UDPFd() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess == nil {
		return -1
	}
	return t.sess.UDPFd()
}

// Probe checks that an ICMP echo to the server tunnel address comes back.
// Call it after the QUIC socket is excluded from the VPN and before forwarding
// starts. timeoutMs <= 0 uses 3 seconds. A failure closes the session.
func (t *Tunnel) Probe(timeoutMs int64) error {
	t.mu.Lock()
	sess := t.sess
	stopped := t.stopped
	t.mu.Unlock()
	if stopped || sess == nil {
		return fmt.Errorf("tunnel not dialed")
	}
	if timeoutMs <= 0 {
		timeoutMs = 3000
	}
	return sess.ProbeGateway(time.Duration(timeoutMs) * time.Millisecond)
}

// RTTMillis is the smoothed RTT to the VPN server in milliseconds.
// QUIC reports its path RTT. TCP reports HTTP/2 PING RTT.
// Zero if the session is down or no sample exists yet.
func (t *Tunnel) RTTMillis() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sess == nil {
		return 0
	}
	d := t.sess.RTT()
	if d <= 0 {
		return 0
	}
	return d.Milliseconds()
}

// TrafficBytes is tunnel IP traffic since forwarding started, both directions.
// The total resets when the process restarts. Callers persist the delta.
func (t *Tunnel) TrafficBytes() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.pump == nil {
		return 0
	}
	return t.pump.Bytes()
}

// ServerIP is the VPN server address to exclude from the tunnel (IPv4 or IPv6).
func (t *Tunnel) ServerIP() string {
	t.mu.Lock()
	prof := t.prof
	t.mu.Unlock()
	if prof == nil {
		return ""
	}
	host := clientcore.ServerHost(prof.Server)
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return ""
	}
	for _, ip := range ips {
		if ip.To4() == nil && ip.To16() != nil {
			return ip.String()
		}
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
	}
	return ""
}

// ServerIPv4 is the VPN server's IPv4, used on iOS to exclude the QUIC
// path from the tunnel (there is no VpnService.protect).
func (t *Tunnel) ServerIPv4() string {
	t.mu.Lock()
	prof := t.prof
	t.mu.Unlock()
	if prof == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(prof.Server)
	if err != nil {
		host = prof.Server
	}
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
		return ""
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return ""
	}
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			return v4.String()
		}
	}
	return ""
}

func profileFromConfig(cfg *Config) *clientcore.Profile {
	mtu := cfg.MTU
	if mtu == 0 {
		mtu = 1340
	}
	p := &clientcore.Profile{
		Server:        cfg.Server,
		ServerName:    cfg.ServerName,
		AltPort:       cfg.AltPort,
		HopPorts:      cfg.HopPorts,
		Lookup:        cfg.Lookup,
		CA:            cfg.CAPath,
		Cert:          cfg.CertPath,
		Key:           cfg.KeyPath,
		TUNName:       "",
		MTU:           mtu,
		BindInterface: cfg.BindInterface,
		Transport:     cfg.Transport,
	}
	if cfg.ECHPath != "" {
		ech, err := os.ReadFile(cfg.ECHPath)
		if err != nil {
			log.Printf("ECH config %s: %v (connecting without ECH)", cfg.ECHPath, err)
		} else {
			p.ECH = strings.TrimSpace(string(ech))
		}
	}
	return p
}

func rememberAssigned(t *Tunnel, sess *clientcore.Session) {
	if sess == nil {
		return
	}
	if p, ok := firstPrefix(sess.AssignedPrefixes, false); ok {
		t.lastAddr = p.Addr().String()
		t.lastBits = p.Bits()
	}
	if p, ok := firstPrefix(sess.AssignedPrefixes, true); ok {
		t.lastAddrV6 = p.Addr().String()
	}
}

func firstPrefix(prefixes []netip.Prefix, want6 bool) (netip.Prefix, bool) {
	for _, p := range prefixes {
		is6 := p.Addr().Is6() && !p.Addr().Is4In6()
		if is6 == want6 {
			return p, true
		}
	}
	return netip.Prefix{}, false
}

// Dial establishes the CONNECT-IP session WITHOUT a TUN device. After it
// returns, read AssignedAddr()/AssignedPrefixLen(), configure the platform
// interface, then attach it with StartWithFD (Android) or StartPacketBridge
// (iOS) and begin forwarding.
func Dial(cfg *Config, cb Callback) (t *Tunnel, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("dial panic: %v", r)
			t = nil
		}
	}()
	return dial(cfg, cb, nil, nil)
}

// DialWithPipe is Dial using a Swift UDP session as the QUIC PacketConn.
// iOS must open NEPacketTunnelProvider.createUDPSession (or NWConnection)
// before calling this, and must not complete startTunnel until it returns.
func DialWithPipe(cfg *Config, cb Callback, pipe *DatagramPipe) (t *Tunnel, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("dial panic: %v", r)
			t = nil
		}
	}()
	if pipe == nil || pipe.conn == nil {
		return nil, fmt.Errorf("nil datagram pipe")
	}
	return dial(cfg, cb, pipe, nil)
}

// DialWithStream is Dial using a Swift TCP connection as the net.Conn.
// iOS must open NEPacketTunnelProvider.createTCPConnection before calling this.
func DialWithStream(cfg *Config, cb Callback, stream *StreamPipe) (t *Tunnel, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("dial panic: %v", r)
			t = nil
		}
	}()
	if stream == nil || stream.conn == nil {
		return nil, fmt.Errorf("nil stream pipe")
	}
	return dial(cfg, cb, nil, stream)
}

const dialTimeout = 18 * time.Second

var pendingDial struct {
	sync.Mutex
	cancel context.CancelFunc
}

func setPendingDial(cancel context.CancelFunc) {
	pendingDial.Lock()
	pendingDial.cancel = cancel
	pendingDial.Unlock()
}

// CancelPendingDial aborts an in-flight Dial (DNS/QUIC/TCP). Android calls
// this from Disconnect so a hung whitelist path cannot freeze the UI thread
// or keep Connect running after the user already stopped.
func CancelPendingDial() {
	pendingDial.Lock()
	cancel := pendingDial.cancel
	pendingDial.Unlock()
	if cancel != nil {
		cancel()
	}
}

func dial(cfg *Config, cb Callback, pipe *DatagramPipe, stream *StreamPipe) (*Tunnel, error) {
	if cfg == nil {
		return nil, fmt.Errorf("nil config")
	}
	prof := profileFromConfig(cfg)
	// Dial used to share the session context, so a timeout would kill a live
	// tunnel. Handshake and DNS get their own deadline; forwarding does not.
	dialCtx, dialCancel := context.WithTimeout(context.Background(), dialTimeout)
	setPendingDial(dialCancel)
	defer func() {
		dialCancel()
		setPendingDial(nil)
	}()
	sess, err := connectSession(dialCtx, prof, pipe, stream)
	if err != nil {
		return nil, fmt.Errorf("dial: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if cb != nil {
		if sess.DialAddr != "" {
			cb.OnStatus("CONNECT-IP session established via " + sess.DialAddr)
		} else {
			cb.OnStatus("CONNECT-IP session established")
		}
		if len(sess.AssignedPrefixes) > 0 {
			cb.OnStatus("assigned " + sess.AssignedPrefixes[0].String())
		}
	}
	t := &Tunnel{
		sess: sess, prof: prof, ctx: ctx, cancel: cancel, cb: cb,
		pipe: pipe, stream: stream, plan: clientcore.NewRecoverPlan(prof.Transport),
	}
	rememberAssigned(t, sess)
	return t, nil
}

func connectSession(ctx context.Context, prof *clientcore.Profile, pipe *DatagramPipe, stream *StreamPipe) (*clientcore.Session, error) {
	if stream != nil && stream.conn != nil {
		return clientcore.ConnectWithTCPConn(ctx, prof, nil, stream.conn)
	}
	if pipe != nil && pipe.conn != nil {
		return clientcore.ConnectWithPacketConn(ctx, prof, nil, pipe.conn)
	}
	return clientcore.Connect(ctx, prof, nil)
}

func (t *Tunnel) startWithDevice(dev tun.Device, readyMsg string) error {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		_ = dev.Close()
		return fmt.Errorf("tunnel already stopped")
	}
	if t.started {
		t.mu.Unlock()
		_ = dev.Close()
		return fmt.Errorf("tunnel already started")
	}
	sess := t.sess
	cb := t.cb
	prof := t.prof
	ctx := t.ctx
	t.mu.Unlock()

	if ctx == nil || sess == nil || prof == nil {
		_ = dev.Close()
		return fmt.Errorf("tunnel not dialed")
	}
	if cb != nil && readyMsg != "" {
		cb.OnStatus(readyMsg)
	}
	sess.AttachTUN(dev)

	t.mu.Lock()
	t.started = true
	t.mu.Unlock()

	pump := clientcore.NewPump(sess, dev)
	if t.dataWatch {
		pump.EnableDataWatch()
	}
	t.mu.Lock()
	t.pump = pump
	t.mu.Unlock()
	go t.runPump(ctx, pump, prof, cb)
	if cb != nil {
		cb.OnStatus("forwarding started")
	}
	return nil
}

func (t *Tunnel) runPump(ctx context.Context, pump *clientcore.Pump, prof *clientcore.Profile, cb Callback) {
	err := pump.Run(ctx, func(ctx context.Context) (*clientcore.Session, error) {
		// Swift owns the socket. Redialing on the same NWUDPSession writes a
		// second handshake the server accepts, then the unread reply dies at
		// the 15s handshake timeout and Connect stays stuck. A new socket has
		// to come from the extension.
		if t.stream != nil || t.pipe != nil {
			err := fmt.Errorf("path closed")
			if cb != nil {
				cb.OnError(err.Error())
			}
			if t.cancel != nil {
				t.cancel()
			}
			return nil, err
		}
		s, err := t.restoreSession(ctx, prof, cb)
		if err != nil {
			return nil, err
		}
		if cb != nil {
			via := ""
			if s.DialAddr != "" {
				via = " via " + s.DialAddr
			}
			addr := assignedHost(s)
			if addr != "" {
				cb.OnStatus("reconnected" + via + ", assigned " + addr)
			} else {
				cb.OnStatus("reconnected" + via)
			}
		}
		return s, nil
	})

	t.mu.Lock()
	stopped := t.stopped
	t.mu.Unlock()
	if stopped {
		return
	}
	if err != nil && !errors.Is(err, context.Canceled) && cb != nil {
		cb.OnError(err.Error())
	}
}

// restoreSession dials the next transport and returns it only after an ICMP
// echo crosses the new session. The status callback runs before that echo
// so Android can protect and bind the new socket first. Automatic mode
// tries UDP once, then TCP. TCP stays selected after it has carried data.
func (t *Tunnel) restoreSession(ctx context.Context, prof *clientcore.Profile, cb Callback) (*clientcore.Session, error) {
	t.mu.Lock()
	t.sess = nil
	t.mu.Unlock()
	if cb != nil {
		cb.OnStatus("reconnecting")
	}
	steps := t.plan.Steps()
	var last error
	for _, step := range steps {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		log.Printf("restore: trying %s", step)
		next := *prof
		next.Transport = step
		s, err := connectSession(ctx, &next, nil, nil)
		if err != nil {
			last = err
			log.Printf("restore: %s dial failed: %v", step, err)
			continue
		}
		if err := t.publishSession(s, cb); err != nil {
			return nil, err
		}
		// Protect/bind the new fd before any tunnel packet is written.
		if cb != nil {
			cb.OnStatus("reconnecting")
		}
		if err := s.ProbeGateway(3 * time.Second); err != nil {
			last = err
			log.Printf("restore: %s data check failed: %v", step, err)
			t.dropSession(s)
			continue
		}
		t.plan.ConfirmTCP(step)
		log.Printf("restore: %s data ok", step)
		return s, nil
	}
	if last == nil {
		last = fmt.Errorf("restore failed")
	}
	return nil, last
}

func (t *Tunnel) publishSession(s *clientcore.Session, cb Callback) error {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		s.Close()
		return context.Canceled
	}
	prev := t.lastAddr
	newAddr := assignedHost(s)
	cancel := t.cancel
	if prev != "" && newAddr != "" && prev != newAddr {
		t.mu.Unlock()
		log.Printf("assigned address changed %s -> %s; requesting TUN rebuild", prev, newAddr)
		s.Close()
		if cb != nil {
			cb.OnStatus("assigned-ip-changed")
		}
		if cancel != nil {
			cancel()
		}
		return context.Canceled
	}
	t.sess = s
	rememberAssigned(t, s)
	t.mu.Unlock()
	return nil
}

func (t *Tunnel) dropSession(s *clientcore.Session) {
	t.mu.Lock()
	if t.sess == s {
		t.sess = nil
	}
	t.mu.Unlock()
	if s != nil {
		s.Close()
	}
}

func assignedHost(s *clientcore.Session) string {
	if s == nil || len(s.AssignedPrefixes) == 0 {
		return ""
	}
	return s.AssignedPrefixes[0].Addr().String()
}

// FirstAddress returns the first server-assigned address as a string.
func (t *Tunnel) FirstAddress() string {
	return t.AssignedAddr()
}

// Stop gracefully closes the tunnel. Idempotent. Does not close an Android
// TUN fd; the Java wrapper owns that ParcelFileDescriptor. On iOS it closes
// the packet bridge so ReadPacket unblocks.
func (t *Tunnel) Stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	cancel := t.cancel
	sess := t.sess
	pipe := t.pipe
	stream := t.stream
	bridge := t.bridge
	t.mu.Unlock()
	// Close outside the lock. Session shutdown writes through the pipe, and
	// holding mu there deadlocks the extension queue on a dead NE socket.
	if cancel != nil {
		cancel()
	}
	if sess != nil {
		sess.Close()
	}
	if pipe != nil {
		_ = pipe.Close()
	}
	if stream != nil {
		_ = stream.Close()
	}
	if bridge != nil {
		_ = bridge.Close()
	}
}

// SetVerbose enables verbose diagnostic logging from the core.
func SetVerbose(on bool) { clientcore.Verbose = on }
