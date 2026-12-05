package clientcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"sync"
	"time"

	connectip "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.zx2c4.com/wireguard/tun"
)

// tunOffset is the buffer space before packet data for wireguard/tun
// (device.MessageTransportHeaderSize from wireguard-go). It must match
// the server-side value.
const tunOffset = 16

// Verbose enables detailed diagnostic logs (per-packet tracing
// conn→TUN, TTL normalization, etc.). Disabled by default because
// these logs are too noisy for production. Wrappers set it via -verbose.
var Verbose bool

// vlog prints a diagnostic message only when Verbose=true.
func vlog(format string, args ...any) {
	if Verbose {
		log.Printf(format, args...)
	}
}

// packetSession is the CONNECT-IP packet pipe. QUIC uses connect-ip-go.
// TCP uses the HTTP/2 capsule session.
type packetSession interface {
	ReadPacket([]byte) (int, error)
	WritePacket([]byte) ([]byte, error)
	Close() error
}

// Session is an active VPN connection. It keeps QUIC/UDP or TCP resources and TUN,
// and supports graceful shutdown. Created via Connect.
type Session struct {
	udpConn *net.UDPConn
	qconn   *quic.Conn
	ipconn  packetSession
	dev     tun.Device

	// Transport is "udp" or "tcp": the path this session actually opened.
	Transport string

	// AssignedPrefixes are the addresses assigned by the server to the client
	// (used by the platform wrapper to configure TUN and routes).
	AssignedPrefixes []netip.Prefix
	// Routes are the routes advertised by the server (usually 0.0.0.0/0).
	Routes []connectip.IPRoute
	// DialAddr is the UDP host:port that won the handshake (profile or alternate).
	DialAddr string

	closeOnce sync.Once
	done      chan struct{}
}

// buildTLSConfig builds tls.Config from the profile: server certificate
// verification using CA (mandatory if CA is set) + client certificate for mTLS.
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

	// Optional "disable certificate verification" toggle (checkbox in the UI /
	// -insecure flag / [tls].insecure in the profile). Some setups fail the TLS
	// handshake on server certificate validation (self-signed / hostname
	// mismatch); enabling this lets the client connect anyway. INSECURE: it
	// disables authentication of the server, so use it only for troubleshooting.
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

// Connect establishes a MASQUE CONNECT-IP session using the profile.
// dev is a ready TUN interface created externally by the platform wrapper
// (the core does not create TUN or modify routes). After a successful Connect,
// the caller configures address/routes using s.AssignedPrefixes/s.Routes,
// then starts s.Run(ctx).
//
// QUIC starts at once, on version 2 and with ECH when the profile has it.
// What else is opened, and when, is dialCandidates: no reachability probe
// is sent first.
func Connect(ctx context.Context, p *Profile, dev tun.Device) (*Session, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}

	addrs, err := resolveDialAddrs(p.Server, p.AltPort)
	if err != nil {
		return nil, fmt.Errorf("resolve server %q: %w", p.Server, err)
	}

	tlsConf, err := buildTLSConfig(p)
	if err != nil {
		return nil, err
	}

	t, err := raceDials(ctx, connectDials(TransportMode(p.Transport), p, addrs, tlsConf))
	if err != nil {
		return nil, err
	}
	return t.session(ctx, p, dev)
}

// AttachTUN binds a TUN device to a session created with dev=nil (two-phase
// connect / reconnect). Must be called before Run or Pump.
func (s *Session) AttachTUN(dev tun.Device) {
	s.dev = dev
}

// RTT is the smoothed path RTT to the MASQUE server. QUIC uses its
// connection stats. TCP uses HTTP/2 PING samples. Zero if unknown.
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

// Run starts bidirectional conn↔TUN forwarding and blocks until
// completion (an error on either side, s.Close(), or ctx cancellation).
// Returns the first stop reason.
func (s *Session) Run(ctx context.Context) error {
	errCh := make(chan error, 2)
	mtu, err := s.dev.MTU()
	if err != nil || mtu <= 0 {
		mtu = TunnelMTU
	}

	// conn → TUN: write packets from the server (responses from the internet)
	// into TUN, where the OS reads them and delivers them to applications.
	go func() {
		buf := make([]byte, tunOffset+mtu+64)
		var inCount int // diagnostics: how many packets came from conn into TUN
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

	// TUN → conn: send packets from applications (from TUN) to the server.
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
		var fixedCount int // how many packets had TTL raised (diagnostics)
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
				// Raise too-small TTL/Hop Limit, otherwise connect-ip
				// will drop the packet ("Hop Limit too small"). A general fix for all
				// platforms (especially relevant for Windows routing into TUN).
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

// Close gracefully terminates the session: closes CONNECT-IP first (so the server
// immediately releases the address back to the pool), then QUIC and UDP. TUN is NOT
// closed here — its lifecycle is managed by the platform wrapper (it created it, so it
// also closes it, together with route rollback).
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
		if s.ipconn != nil {
			s.ipconn.Close() // sends CONNECT-IP close → server performs Release
		}
		if s.qconn != nil {
			s.qconn.CloseWithError(0, reason)
		}
		if s.udpConn != nil {
			s.udpConn.Close()
		}
		log.Printf("session closed (%s)", reason)
	})
}

// Keepalive must be shorter than idle so PINGs reset the timeout while the
// process is running. Idle is the negotiated minimum of both peers, so the
// server uses the same values.
const (
	quicKeepAlivePeriod = 15 * time.Second
	quicMaxIdleTimeout  = 3 * time.Minute
)

// newQUICConfig is the QUIC configuration of a dial. versions is the
// preference order: the first opens the connection, the others follow a
// Version Negotiation.
func newQUICConfig(versions []quic.Version) *quic.Config {
	return &quic.Config{
		EnableDatagrams:   true,
		InitialPacketSize: 1350,
		KeepAlivePeriod:   quicKeepAlivePeriod,
		MaxIdleTimeout:    quicMaxIdleTimeout,
		Versions:          versions,
	}
}
