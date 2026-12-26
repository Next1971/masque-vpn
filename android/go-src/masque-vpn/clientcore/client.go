package clientcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"math/rand/v2"
	"net"
	"net/netip"
	"os"
	"sync"
	"syscall"
	"time"

	connectip "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.zx2c4.com/wireguard/tun"
)

// tunOffset is reserved buffer space before packet data for wireguard/tun
// (device.MessageTransportHeaderSize from wireguard-go). It must match
// the server value.
const tunOffset = 16

// Verbose enables detailed diagnostic logs (per-packet tracing of
// conn→TUN, TTL normalization, and so on). It is disabled by default because
// these logs are noisy in production. Wrappers set it from the -verbose flag.
var Verbose bool

// vlog prints diagnostic messages only when Verbose=true.
func vlog(format string, args ...any) {
	if Verbose {
		log.Printf(format, args...)
	}
}

// packetSession is the CONNECT-IP packet pipe. QUIC uses connect-ip-go;
// TCP uses the HTTP/2 capsule session.
type packetSession interface {
	ReadPacket([]byte) (int, error)
	WritePacket([]byte) ([]byte, error)
	Close() error
}

// Session is an active VPN connection. It owns QUIC/UDP or TCP resources and
// TUN and can close gracefully. It is created by Connect.
type Session struct {
	udpConn    *net.UDPConn
	packetConn net.PacketConn
	ownUDP     bool
	qconn      *quic.Conn
	tcpConn    *net.TCPConn
	// isTCP is set for every TCP session; tcpConn only when the socket is a
	// plain *net.TCPConn (iOS passes a Network Extension wrapper).
	isTCP  bool
	ipconn packetSession
	dev    tun.Device

	// AssignedPrefixes are addresses assigned to the client by the server (for
	// TUN and route configuration by the platform wrapper).
	AssignedPrefixes []netip.Prefix
	// Routes are routes advertised by the server (usually 0.0.0.0/0).
	Routes []connectip.IPRoute
	// DialAddr is the UDP host:port that won the handshake (profile or alternate).
	DialAddr string

	closeOnce sync.Once
	done      chan struct{}
}

// buildTLSConfig builds tls.Config from the profile: server certificate verification
// by CA (required when a CA is set) plus a client certificate for mTLS.
func buildTLSConfig(p *Profile) (*tls.Config, error) {
	tlsConf := &tls.Config{
		ServerName: p.ServerName,
		NextProtos: []string{http3.NextProtoH3},
	}

	if p.CA != "" {
		caPEM, err := os.ReadFile(p.CA)
		if err != nil {
			return nil, fmt.Errorf("read CA %q: %w", p.CA, err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return nil, fmt.Errorf("failed to parse CA %q", p.CA)
		}
		tlsConf.RootCAs = pool
	} else if !p.Insecure {
		return nil, fmt.Errorf(
			"server CA certificate is required; configure CA or explicitly enable insecure mode for troubleshooting",
		)
	}

	// Optional "disable certificate verification" toggle ([tls].insecure in the
	// profile). INSECURE: it disables authentication of the server, so it should
	// only be used to troubleshoot certificate problems.
	if p.Insecure {
		tlsConf.InsecureSkipVerify = true
	}

	if p.Cert != "" && p.Key != "" {
		clientCert, err := tls.LoadX509KeyPair(p.Cert, p.Key)
		if err != nil {
			return nil, fmt.Errorf("load client keypair: %w", err)
		}
		tlsConf.Certificates = []tls.Certificate{clientCert}
	}
	if p.ECH != "" {
		list, err := echConfigList(p.ECH)
		if err != nil {
			return nil, fmt.Errorf("profile: [tls].ech: %w", err)
		}
		// ECH is TLS 1.3 only, which both transports use anyway.
		tlsConf.MinVersion = tls.VersionTLS13
		tlsConf.EncryptedClientHelloConfigList = list
	}
	return tlsConf, nil
}

// Connect establishes a MASQUE CONNECT-IP session from the profile.
// dev is a ready TUN interface created externally by the platform wrapper
// (the core does not create TUN or modify routes). After Connect succeeds,
// the caller configures the address/routes from s.AssignedPrefixes/s.Routes,
// then starts s.Run(ctx).
//
// dev may be nil for a two-phase flow (needed on Android, where the TUN
// address must be known before the interface is created): call Connect with
// dev=nil, read s.AssignedPrefixes, build the platform TUN with that address,
// then s.AttachTUN(dev) before s.Run(ctx).
//
// QUIC starts at once, on version 2 and with ECH when the profile has it.
// What else is opened, and when, is dialCandidates: no reachability probe
// is sent first.
func Connect(ctx context.Context, p *Profile, dev tun.Device) (*Session, error) {
	return ConnectWithPacketConn(ctx, p, dev, nil)
}

// ConnectWithTCPConn is Connect using an already-open TCP socket. iOS passes
// a Network Extension NWTCPConnection wrapper; Android keeps using Connect.
func ConnectWithTCPConn(ctx context.Context, p *Profile, dev tun.Device, conn net.Conn) (sess *Session, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("connect panic: %v", r)
			sess = nil
		}
	}()
	if conn == nil {
		return nil, fmt.Errorf("nil tcp conn")
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	tlsConf, err := buildTLSConfig(p)
	if err != nil {
		return nil, err
	}
	dialAddr := p.Server
	if addr := conn.RemoteAddr(); addr != nil && addr.String() != "" {
		dialAddr = addr.String()
	}
	link, err := openTCPLink(ctx, p, tlsConf, dialAddr, conn)
	if err != nil {
		return nil, err
	}
	return link.session(ctx, p, dev)
}

// ConnectWithPacketConn is Connect with an optional PacketConn. iOS passes a
// Network Extension UDP session wrapper; a nil pc uses a BSD socket (Android).
func ConnectWithPacketConn(ctx context.Context, p *Profile, dev tun.Device, pc net.PacketConn) (sess *Session, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("connect panic: %v", r)
			sess = nil
		}
	}()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	addrs, err := resolveDialAddrsCtx(ctx, p.Server, p.AltPort, p.HopPorts, p.Lookup)
	if err != nil {
		return nil, fmt.Errorf("resolve server %q: %w", p.Server, err)
	}

	tlsConf, err := buildTLSConfig(p)
	if err != nil {
		return nil, err
	}

	// iOS supplies one UDP session aimed at the profile port. It carries one
	// QUIC connection: a second version would need a second socket, and iOS
	// owns TCP via ConnectWithTCPConn, so neither is raced here.
	if pc != nil {
		leg := &quicLeg{packetConn: pc, ownUDP: false, addr: addrs[0].String()}
		if err := leg.dial(ctx, addrs[0], tlsConf, quicVersions); err != nil {
			return nil, err
		}
		return finishCONNECTIP(ctx, p, leg, dev)
	}

	t, err := raceDials(ctx, connectDials(TransportMode(p.Transport), p, addrs, tlsConf))
	if err != nil {
		return nil, err
	}
	return t.session(ctx, p, dev)
}

// AttachTUN binds a TUN device to a session that was created with dev=nil
// (two-phase flow). It must be called before Run.
func (s *Session) AttachTUN(dev tun.Device) {
	s.dev = dev
}

// RTT is the smoothed path RTT to the MASQUE server. QUIC uses its
// connection stats. TCP uses HTTP/2 PING samples. Zero if unknown.
// TransportName is "tcp" or "udp": the path this session actually opened.
func (s *Session) TransportName() string {
	if s == nil {
		return ""
	}
	if s.isTCP || s.tcpConn != nil {
		return "tcp"
	}
	return "udp"
}

func (s *Session) RTT() time.Duration {
	if s == nil {
		return 0
	}
	if s.qconn != nil {
		return s.qconn.ConnectionStats().SmoothedRTT
	}
	if ip, ok := s.ipconn.(*tcpIP); ok {
		return ip.rtt()
	}
	return 0
}

// UDPFd returns the underlying UDP socket fd for VpnService.protect / bindSocket.
// -1 if the session has no live socket.
func (s *Session) UDPFd() int {
	if s == nil {
		return -1
	}
	if s.tcpConn != nil {
		return rawFd(s.tcpConn)
	}
	if s.udpConn == nil {
		return -1
	}
	return rawFd(s.udpConn)
}

func rawFd(c syscall.Conn) int {
	sc, err := c.SyscallConn()
	if err != nil {
		return -1
	}
	var fd int
	if err := sc.Control(func(raw uintptr) { fd = int(raw) }); err != nil || fd <= 0 {
		return -1
	}
	return fd
}

// Run starts bidirectional conn↔TUN forwarding and blocks until
// completion (an error on either side, s.Close(), or context cancellation).
// It returns the first termination reason.
func (s *Session) Run(ctx context.Context) error {
	if s.dev == nil {
		return fmt.Errorf("no TUN device attached (call AttachTUN before Run)")
	}
	errCh := make(chan error, 2)
	mtu, err := s.dev.MTU()
	if err != nil || mtu <= 0 {
		mtu = TunnelMTU
	}

	// conn → TUN: write packets from the server (Internet replies) to TUN,
	// where the OS reads them and delivers them to applications.
	go func() {
		buf := make([]byte, tunOffset+mtu+64)
		var inCount int // diagnostics: packets received from conn into TUN
		for {
			n, err := s.ipconn.ReadPacket(buf[tunOffset:])
			if err != nil {
				errCh <- fmt.Errorf("conn read: %w", err)
				return
			}
			inCount++
			if Verbose && inCount <= 6 {
				vlog("conn→TUN packet #%d: %s (%d bytes)", inCount, describePkt(buf[tunOffset:tunOffset+n]), n)
			}
			if _, err := s.dev.Write([][]byte{buf[:tunOffset+n]}, tunOffset); err != nil {
				errCh <- fmt.Errorf("tun write: %w", err)
				return
			}
		}
	}()

	// TUN → conn: send application packets (from TUN) to the server.
	go func() {
		batch := s.dev.BatchSize()
		if batch < 1 {
			batch = 1
		}
		bufs := make([][]byte, batch)
		sizes := make([]int, batch)
		for i := range bufs {
			bufs[i] = make([]byte, tunOffset+mtu+64)
		}
		var fixedCount int // packets with raised TTL (diagnostics)
		for {
			k, err := s.dev.Read(bufs, sizes, tunOffset)
			if err != nil {
				errCh <- fmt.Errorf("tun read: %w", err)
				return
			}
			select {
			case <-s.done:
				return
			default:
			}
			for i := 0; i < k; i++ {
				pkt := bufs[i][tunOffset : tunOffset+sizes[i]]
				if orig, fixed := normalizeTTL(pkt); fixed {
					fixedCount++
					if fixedCount <= 3 {
						vlog("raised low TTL/HopLimit %d→%d on outgoing packet (%d bytes)", orig, fixTTL, len(pkt))
					}
				}
				if drop, _ := prepareOutgoing(pkt, s.AssignedPrefixes); drop {
					continue
				}
				if _, err := s.ipconn.WritePacket(pkt); err != nil {
					errCh <- fmt.Errorf("conn write: %w", err)
					return
				}
			}
		}
	}()

	log.Printf("forwarding started (conn↔TUN)")

	var runErr error
	select {
	case runErr = <-errCh:
	case <-ctx.Done():
		runErr = ctx.Err()
	}
	s.Close()
	return runErr
}

// Close terminates the session gracefully: it closes CONNECT-IP (the server immediately
// returns the address to the pool), then QUIC and UDP. TUN is NOT closed here;
// the platform wrapper manages its lifecycle (it created it and
// closes it, together with route rollback). Android reconnect (Pump) relies
// on that: a new Session is dialed against the same TUN device.
func (s *Session) Close() error {
	s.closeReason("client shutdown")
	return nil
}

// Abandon closes a session the path stopped answering on. Pump treats the
// resulting read error like any other drop and dials again.
func (s *Session) Abandon(reason string) {
	if reason == "" {
		reason = "path silent"
	}
	s.closeReason(reason)
}

func (s *Session) closeReason(reason string) {
	s.closeOnce.Do(func() {
		close(s.done)
		// A dead NE socket makes CloseWithError wait on a write that will
		// not complete. iOS then will not start the next tunnel until this
		// returns, so Connect sits idle for several seconds.
		done := make(chan struct{})
		go func() {
			defer close(done)
			if s.ipconn != nil {
				_ = s.ipconn.Close() // sends CONNECT-IP close → server calls Release
			}
			if s.qconn != nil {
				_ = s.qconn.CloseWithError(0, reason)
			}
			if s.tcpConn != nil {
				_ = s.tcpConn.Close()
			}
			// Shared PacketConn (iOS NE UDP session) outlives a single QUIC
			// session so reconnect can reuse it. Only close sockets we opened.
			if s.ownUDP && s.udpConn != nil {
				_ = s.udpConn.Close()
			}
		}()
		select {
		case <-done:
		case <-time.After(time.Second):
			log.Printf("session close still waiting: %s", reason)
		}
		log.Printf("session closed: %s", reason)
	})
}

// Keepalive must be shorter than idle so PINGs reset the timeout while the
// process is running. The library sends a keepalive PING every
// min(KeepAlivePeriod, idle/2) measured from the last packet received, and
// sets that interval once per connection, so the cadence cannot be jittered
// inside a connection. It is varied between connections instead: every dial
// picks its own idle timeout, and a session that goes silent is also given
// up sooner than after three minutes. Idle is the negotiated minimum of both
// peers, so the server follows. Android still has to keep the process awake
// (partial wake lock); a frozen process never sends these PINGs.
const (
	quicKeepAlivePeriod = 15 * time.Second
	quicMinIdleTimeout  = 25 * time.Second
	quicMaxIdleTimeout  = 50 * time.Second
	tcpMinPingInterval  = 12 * time.Second
	tcpMaxPingInterval  = 28 * time.Second
)

func jitteredIdleTimeout() time.Duration {
	return quicMinIdleTimeout + time.Duration(rand.Int64N(int64(quicMaxIdleTimeout-quicMinIdleTimeout)))
}

func jitteredPingInterval() time.Duration {
	return tcpMinPingInterval + time.Duration(rand.Int64N(int64(tcpMaxPingInterval-tcpMinPingInterval)))
}

// newQUICConfig is the QUIC configuration of a dial. versions is the
// preference order: the first opens the connection, the others follow a
// Version Negotiation.
func newQUICConfig(versions []quic.Version) *quic.Config {
	return &quic.Config{
		EnableDatagrams:      true,
		InitialPacketSize:    1350,
		KeepAlivePeriod:      quicKeepAlivePeriod,
		MaxIdleTimeout:       jitteredIdleTimeout(),
		HandshakeIdleTimeout: 15 * time.Second,
		Versions:             versions,
	}
}
