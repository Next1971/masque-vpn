package clientcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/http2/hpack"
)

// The server's name is resolved over DNS-over-HTTPS, so that the local
// resolver never sees it and a plain DNS answer cannot be rewritten on the
// way. Two public resolvers are raced by address, which needs no lookup of
// its own; each gets a browser-shaped TLS handshake and HTTP/2 like the VPN
// server does. When both fail, the system resolver is asked, as before.

const (
	dohTimeout = 4 * time.Second
	// dohMaxMessage is the largest answer kept; the usual one is far smaller.
	dohMaxMessage = 64 << 10
)

type dohServerSpec struct{ name, ip string }

var dohServers = []dohServerSpec{
	{"cloudflare-dns.com", "1.1.1.1"},
	{"dns.google", "8.8.8.8"},
}

// DoHDial opens the TCP connection to a resolver's address. The core dials
// for itself; iOS passes a Network Extension connection that stays on the
// physical path.
type DoHDial func(ctx context.Context, ip string) (net.Conn, error)

// dohDial and dohRoots are what the core uses when it resolves for itself.
// Tests replace them.
var (
	dohDial  DoHDial = dialDoH
	dohRoots *x509.CertPool
)

// dialDoH opens the TCP connection to a resolver's address.
func dialDoH(ctx context.Context, ip string) (net.Conn, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "443"))
}

// dohResolver is the state behind one resolver: its HTTP/2 connection to
// each public resolver, opened on first use.
type dohResolver struct {
	dial  DoHDial
	roots *x509.CertPool
	mu    sync.Mutex
	conns map[string]*dohServer // by resolver name
}

// close closes the connections to the resolvers.
func (r *dohResolver) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, s := range r.conns {
		if s.h2 != nil {
			s.h2.Close()
		}
		delete(r.conns, name)
	}
}

// dohServer is one resolver's connection, opened once.
type dohServer struct {
	h2   *h2Conn
	once sync.Once
	err  error
}

// newDoHResolver returns a Go resolver whose queries travel over HTTPS.
func newDoHResolver(dial DoHDial) *net.Resolver {
	return newDoHResolverWith(dial, dohRoots)
}

// newDoHResolverWith takes the root store the resolvers' certificates are
// checked against (nil = the system's).
func newDoHResolverWith(dial DoHDial, roots *x509.CertPool) *net.Resolver {
	r := &dohResolver{dial: dial, roots: roots, conns: map[string]*dohServer{}}
	return &net.Resolver{PreferGo: true, Dial: r.dialDNS}
}

// conn is the resolver's HTTP/2 connection, opened on first use.
func (s *dohServer) conn(ctx context.Context, name, ip string, r *dohResolver) (*h2Conn, error) {
	s.once.Do(func() {
		raw, err := r.dial(ctx, ip)
		if err != nil {
			s.err = err
			return
		}
		if tc, ok := raw.(*net.TCPConn); ok {
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(time.Minute)
		}
		conf := &tls.Config{ServerName: name, RootCAs: r.roots, MinVersion: tls.VersionTLS13}
		uconn, _, err := uconnHandshake(ctx, conf, &splitFirstWrite{Conn: raw})
		if err != nil {
			raw.Close()
			s.err = err
			return
		}
		s.h2, err = newH2Conn(uconn)
		if err != nil {
			raw.Close()
		}
	})
	return s.h2, s.err
}

// dialDNS is what the Go resolver dials: it returns a connection that
// carries one DNS query in the resolver's two-byte length framing.
// A resolver that is already connected answers; otherwise they are tried in
// turn.
func (r *dohResolver) dialDNS(ctx context.Context, _, _ string) (net.Conn, error) {
	var errs []error
	for _, s := range r.servers() {
		h2, err := r.ask(ctx, s)
		if err == nil {
			return &dohConn{ctx: ctx, h2: h2, server: s.name}, nil
		}
		errs = append(errs, err)
	}
	return nil, errors.Join(errs...)
}

// servers lists the resolvers, a connected one first.
func (r *dohResolver) servers() []dohServerSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	var live, rest []dohServerSpec
	for _, s := range dohServers {
		if c := r.conns[s.name]; c != nil && c.h2 != nil {
			live = append(live, s)
		} else {
			rest = append(rest, s)
		}
	}
	return append(live, rest...)
}

func (r *dohResolver) ask(ctx context.Context, spec dohServerSpec) (*h2Conn, error) {
	r.mu.Lock()
	srv := r.conns[spec.name]
	if srv == nil {
		srv = &dohServer{}
		r.conns[spec.name] = srv
	}
	r.mu.Unlock()

	h2, err := srv.conn(ctx, spec.name, spec.ip, r)
	if err != nil {
		// A dead connection is not kept: the next lookup opens a new one.
		r.mu.Lock()
		if r.conns[spec.name] == srv {
			delete(r.conns, spec.name)
		}
		r.mu.Unlock()
		return nil, fmt.Errorf("doh %s: %w", spec.name, err)
	}
	return h2, nil
}

// dohConn is one DNS exchange as a net.Conn. The resolver writes a
// length-prefixed query and reads a length-prefixed answer.
type dohConn struct {
	ctx    context.Context
	h2     *h2Conn
	server string
	buf    []byte
	done   bool
}

func (c *dohConn) Write(p []byte) (int, error) {
	if len(p) < 2 {
		return 0, errors.New("doh: short query")
	}
	n := min(int(binary.BigEndian.Uint16(p[:2]))+2, len(p))
	msg, err := exchangeDoH(c.ctx, c.h2, c.server, p[2:n])
	if err != nil {
		return 0, err
	}
	c.buf = binary.BigEndian.AppendUint16(nil, uint16(len(msg)))
	c.buf = append(c.buf, msg...)
	return n, nil
}

func (c *dohConn) Read(p []byte) (int, error) {
	if len(c.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.buf)
	c.buf = c.buf[n:]
	return n, nil
}

func (c *dohConn) Close() error { return nil }

// The resolver sets deadlines on its connections; the exchange is bounded
// by the lookup's context instead.
func (c *dohConn) LocalAddr() net.Addr              { return doHAddr(c.server) }
func (c *dohConn) RemoteAddr() net.Addr             { return doHAddr(c.server) }
func (c *dohConn) SetDeadline(time.Time) error      { return nil }
func (c *dohConn) SetReadDeadline(time.Time) error  { return nil }
func (c *dohConn) SetWriteDeadline(time.Time) error { return nil }

type doHAddr string

func (a doHAddr) Network() string { return "tcp" }
func (a doHAddr) String() string  { return string(a) + ":443" }

// exchangeDoH sends one DNS message as RFC 8484 does and returns the answer.
func exchangeDoH(ctx context.Context, h2 *h2Conn, server string, query []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, dohTimeout)
	defer cancel()
	stream, err := h2.request([]hpack.HeaderField{
		{Name: ":method", Value: "POST"},
		{Name: ":scheme", Value: "https"},
		{Name: ":authority", Value: server},
		{Name: ":path", Value: "/dns-query"},
		{Name: "accept", Value: "application/dns-message"},
		{Name: "content-type", Value: "application/dns-message"},
		{Name: "content-length", Value: strconv.Itoa(len(query))},
		{Name: "user-agent", Value: chromeUserAgent},
		{Name: "accept-encoding", Value: "gzip, deflate, br"},
	})
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	// The body goes out before the answer is waited for: the server reads
	// it before it answers anything.
	if _, err := stream.Write(query); err != nil {
		return nil, err
	}
	if err := stream.CloseWrite(); err != nil {
		return nil, err
	}
	status, _, err := stream.status(ctx)
	if err != nil {
		return nil, err
	}
	if status != "200" {
		return nil, fmt.Errorf("doh %s: HTTP %s", server, status)
	}
	answer := make([]byte, 0, 512)
	buf := make([]byte, 4096)
	for {
		n, err := stream.Read(buf)
		answer = append(answer, buf[:n]...)
		if len(answer) > dohMaxMessage {
			return nil, errors.New("doh: answer too large")
		}
		if err == io.EOF {
			return answer, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// LookupHost resolves host over DoH. It is for the platforms that resolve
// outside the core (iOS); a failure is theirs to fall back from. IPv6 first,
// as the core orders them.
func LookupHost(host string, dial DoHDial) ([]string, error) {
	return LookupHostCtx(context.Background(), host, dial)
}

// LookupHostCtx is LookupHost with a context.
func LookupHostCtx(ctx context.Context, host string, dial DoHDial) ([]string, error) {
	if dial == nil {
		dial = dohDial
	}
	ctx, cancel := context.WithTimeout(ctx, dohTimeout)
	defer cancel()
	r := &dohResolver{dial: dial, roots: dohRoots, conns: map[string]*dohServer{}}
	defer r.close()
	addrs, err := (&net.Resolver{PreferGo: true, Dial: r.dialDNS}).LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP.String())
	}
	return out, nil
}

// resolveLookup resolves host the way the profile asks: over DoH first for a
// name (an address is returned as itself), the system resolver otherwise or
// when DoH does not answer. IPv6 first, as resolveDialAddrsCtx sorts them.
func resolveLookup(ctx context.Context, host, lookup string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	if lookup != "system" {
		r := &dohResolver{dial: dohDial, roots: dohRoots, conns: map[string]*dohServer{}}
		ips, err := (&net.Resolver{PreferGo: true, Dial: r.dialDNS}).LookupIPAddr(ctx, host)
		r.close()
		if err == nil && len(ips) > 0 {
			out := make([]net.IP, 0, len(ips))
			for _, a := range ips {
				out = append(out, a.IP)
			}
			return out, nil
		}
		if err == nil {
			err = errors.New("no addresses")
		}
		log.Printf("doh lookup %q failed, using the system resolver: %v", host, err)
	}
	return lookupSystem(ctx, host)

}

func lookupSystem(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}
