package clientcore

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Next1971/masque-vpn/internal/echconfig"
	connectip "github.com/quic-go/connect-ip-go"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"github.com/yosida95/uritemplate/v3"
	"golang.org/x/net/http2"
)

const (
	quicV1       = 0x00000001
	quicV2       = 0x6b3343cf
	probeVersion = 0x0a0a0a0a // version field of the reachability probe that was sent before
	tunnelName   = "masque.test"
)

// shortenStartDelays makes the staggered starts of a test's connection race
// come close together.
func shortenStartDelays(t *testing.T, version, tcp, ech time.Duration) {
	t.Helper()
	oldV, oldT, oldE := quicVersionStartDelay, tcpStartDelay, echFallbackDelay
	quicVersionStartDelay, tcpStartDelay, echFallbackDelay = version, tcp, ech
	t.Cleanup(func() { quicVersionStartDelay, tcpStartDelay, echFallbackDelay = oldV, oldT, oldE })
}

type testPKI struct {
	pool                      *x509.CertPool
	server                    tls.Certificate
	caPath, certPath, keyPath string
}

func newTestPKI(t *testing.T) *testPKI {
	t.Helper()
	ca, caKey := mintCA(t)
	client := mintLeaf(t, ca, caKey, "masque-client-1", false)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	dir := t.TempDir()
	k := &testPKI{pool: pool, server: mintLeaf(t, ca, caKey, tunnelName, true)}
	k.caPath, k.certPath, k.keyPath = filepath.Join(dir, "ca.pem"), filepath.Join(dir, "client.pem"), filepath.Join(dir, "client.key")
	keyDER, err := x509.MarshalECPrivateKey(client.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	for path, block := range map[string]*pem.Block{
		k.caPath:   {Type: "CERTIFICATE", Bytes: ca.Raw},
		k.certPath: {Type: "CERTIFICATE", Bytes: client.Certificate[0]},
		k.keyPath:  {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func (k *testPKI) profile(server string) *Profile {
	return &Profile{Server: server, ServerName: tunnelName, CA: k.caPath, Cert: k.certPath, Key: k.keyPath}
}

// serverTLS requires a client certificate from the pool, as the server does.
func (k *testPKI) serverTLS(keys []tls.EncryptedClientHelloKey) *tls.Config {
	conf := &tls.Config{Certificates: []tls.Certificate{k.server}, ClientCAs: k.pool, ClientAuth: tls.RequireAndVerifyClientCert}
	if len(keys) > 0 {
		conf.MinVersion = tls.VersionTLS13
		conf.EncryptedClientHelloKeys = keys
	}
	return conf
}

type echServer struct {
	key  *echconfig.Key
	keys []tls.EncryptedClientHelloKey
}

func newECHServer(t *testing.T) echServer {
	t.Helper()
	key, err := echconfig.Generate(tunnelName)
	if err != nil {
		t.Fatal(err)
	}
	return echServer{key: key, keys: []tls.EncryptedClientHelloKey{{Config: key.Config, PrivateKey: key.Private.Bytes(), SendAsRetry: true}}}
}

// use makes the profile offer this server's ECH config.
func (e echServer) use(p *Profile) *Profile {
	p.ECH = base64.StdEncoding.EncodeToString(e.key.ConfigList)
	return p
}

// seenPacketConn records the version of every long-header datagram delivered
// to the server, and can drop one version on the way in.
type seenPacketConn struct {
	net.PacketConn
	mu       sync.Mutex
	versions []uint32
	drop     uint32
}

func (c *seenPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		n, addr, err := c.PacketConn.ReadFrom(p)
		if err != nil {
			return n, addr, err
		}
		if n >= 5 && p[0]&0x80 != 0 {
			if v := binary.BigEndian.Uint32(p[1:5]); v != c.drop {
				c.mu.Lock()
				c.versions = append(c.versions, v)
				c.mu.Unlock()
			} else {
				continue
			}
		}
		return n, addr, err
	}
}

func (c *seenPacketConn) seen() []uint32 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint32(nil), c.versions...)
}

// startQUICServer is the server's UDP side: CONNECT-IP on /vpn, one fixed
// address, sessions that last until the client goes away. Datagrams whose
// version is drop never reach it.
func startQUICServer(t *testing.T, tlsConf *tls.Config, drop uint32) *seenPacketConn {
	t.Helper()
	raw, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	pc := &seenPacketConn{PacketConn: raw, drop: drop}
	ln, err := quic.ListenEarly(pc, http3.ConfigureTLSConfig(tlsConf), &quic.Config{EnableDatagrams: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close(); _ = raw.Close() })
	mux := http.NewServeMux()
	mux.HandleFunc("/vpn", func(w http.ResponseWriter, r *http.Request) {
		preq, err := connectip.ParseProxyRequest(r, uritemplate.MustNew("https://"+tunnelName+"/vpn"))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		conn, err := (&connectip.Proxy{}).Proxy(w, preq)
		if err != nil {
			return
		}
		if err := conn.AssignAddresses([]netip.Prefix{netip.MustParsePrefix("10.8.0.2/32")}); err != nil {
			return
		}
		if err := conn.AdvertiseRoute([]connectip.IPRoute{{StartIP: netip.MustParseAddr("0.0.0.0"), EndIP: netip.MustParseAddr("255.255.255.255"), IPProtocol: 0}}); err != nil {
			return
		}
		buf := make([]byte, 1500)
		for {
			if _, err := conn.ReadPacket(buf); err != nil {
				return
			}
		}
	})
	go func() { _ = (&http3.Server{Handler: mux, EnableDatagrams: true}).ServeListener(ln) }()
	return pc
}

// startTCPServer is the server's TCP side: HTTP/2 CONNECT-IP in capsules on
// a fresh port. wrap, if set, sits between the socket and the TLS server.
func startTCPServer(t *testing.T, tlsConf *tls.Config, wrap func(net.Listener) net.Listener) net.Addr {
	t.Helper()
	raw, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(capsuleTunnel), TLSConfig: tlsConf}
	if err := http2.ConfigureServer(srv, &http2.Server{}); err != nil {
		t.Fatal(err)
	}
	ln := net.Listener(raw)
	if wrap != nil {
		ln = wrap(ln)
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	return raw.Addr()
}

// capsuleTunnel answers the HTTP/2 CONNECT-IP call with one address and one
// route, then keeps the stream open.
func capsuleTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect || r.Header.Get(":protocol") != "connect-ip" || r.URL.Path != "/vpn" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Capsule-Protocol", "?1")
	w.WriteHeader(http.StatusOK)
	bw := bufio.NewWriter(w)
	assign, err := appendAddressAssign([]netip.Prefix{netip.MustParsePrefix("10.8.0.2/32")})
	if err != nil {
		return
	}
	route, err := appendRouteAdvertisement([]tcpRoute{{Start: netip.MustParseAddr("0.0.0.0"), End: netip.MustParseAddr("255.255.255.255")}})
	if err != nil {
		return
	}
	if _, err := bw.Write(assign); err != nil {
		return
	}
	if _, err := bw.Write(route); err != nil {
		return
	}
	if err := bw.Flush(); err != nil {
		return
	}
	w.(http.Flusher).Flush()
	_, _ = io.Copy(io.Discard, r.Body)
}

// silentUDPSamePort binds UDP on the TCP server's port and never answers:
// what a network that drops UDP looks like from the client.
func silentUDPSamePort(t *testing.T, tcpAddr net.Addr) {
	t.Helper()
	_, port, err := net.SplitHostPort(tcpAddr.String())
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: n})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			if _, _, err := udp.ReadFrom(buf); err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() { _ = udp.Close() })
}

func connectOK(t *testing.T, p *Profile) (*Session, time.Duration) {
	t.Helper()
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	sess, err := Connect(ctx, p, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess, time.Since(start)
}

func TestDialCandidates(t *testing.T) {
	shortenStartDelays(t, time.Millisecond, 2*time.Millisecond, 3*time.Millisecond)
	for _, tc := range []struct {
		mode string
		ech  bool
		want []string
	}{
		{"auto", false, []string{"QUIC v2", "QUIC v1", "TCP"}},
		{"auto", true, []string{"QUIC v2", "QUIC v1", "TCP", "TCP without ECH"}},
		{"udp", true, []string{"QUIC v2", "QUIC v1"}},
		{"tcp", false, []string{"TCP"}},
		{"tcp", true, []string{"TCP", "TCP without ECH"}},
	} {
		c := dialCandidates(tc.mode, tc.ech)
		if len(c) != len(tc.want) {
			t.Fatalf("%s ech=%v: %d candidates, want %v", tc.mode, tc.ech, len(c), tc.want)
		}
		for i := range c {
			// Names and delays run in the listed order.
			if c[i].name != tc.want[i] || (i > 0 && c[i].delay < c[i-1].delay) {
				t.Fatalf("%s ech=%v: candidate %d is %+v, want %q", tc.mode, tc.ech, i, c[i], tc.want[i])
			}
		}
		if c[0].delay != 0 {
			t.Fatalf("%s ech=%v: %s does not start at once", tc.mode, tc.ech, c[0].name)
		}
	}
	if c := dialCandidates("auto", true); c[1].delay != time.Millisecond || c[2].delay != 2*time.Millisecond || c[3].delay != 3*time.Millisecond {
		t.Fatalf("auto with ECH delays: %+v", c)
	}
}

// A working path makes exactly one connection: QUIC version 2, with ECH when
// the profile has it, and no probe in front of it.
func TestConnectGoesQUICV2FirstWithoutProbe(t *testing.T) {
	for _, ech := range []bool{false, true} {
		k := newTestPKI(t)
		var srv echServer
		if ech {
			srv = newECHServer(t)
		}
		pc := startQUICServer(t, k.serverTLS(srv.keys), 0)
		p := k.profile(pc.LocalAddr().String())
		if ech {
			srv.use(p)
		}

		sess, elapsed := connectOK(t, p)
		cs := sess.qconn.ConnectionState()
		if cs.Version != quic.Version2 {
			t.Errorf("ech=%v: connected with QUIC %s, want version 2", ech, cs.Version)
		}
		if cs.TLS.ECHAccepted != ech {
			t.Errorf("ech=%v: ECH accepted %v", ech, cs.TLS.ECHAccepted)
		}
		seen := pc.seen()
		if len(seen) == 0 || seen[0] != quicV2 {
			t.Errorf("ech=%v: first datagrams had versions %x, want QUIC v2 first", ech, seen)
		}
		for _, v := range seen {
			if v == probeVersion {
				t.Fatalf("ech=%v: a probe datagram (version 0x0a0a0a0a) was sent", ech)
			}
		}
		if elapsed > time.Second {
			t.Errorf("ech=%v: connect took %v on loopback", ech, elapsed)
		}
	}
}

func TestConnectOpensTCPWhenUDPIsSilent(t *testing.T) {
	shortenStartDelays(t, 200*time.Millisecond, 200*time.Millisecond, time.Second)
	k := newTestPKI(t)
	addr := startTCPServer(t, k.serverTLS(nil), nil)
	silentUDPSamePort(t, addr)

	sess, elapsed := connectOK(t, k.profile(addr.String()))
	if sess.qconn != nil || sess.tcpConn == nil {
		t.Fatalf("session is not on TCP: qconn %v tcp %v", sess.qconn, sess.tcpConn)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("TCP came up after %v", elapsed)
	}
}

// A network that drops version 2 packets still gets QUIC, on version 1.
func TestConnectTriesQUICV1WhenV2IsDropped(t *testing.T) {
	const v1Delay = 300 * time.Millisecond
	shortenStartDelays(t, v1Delay, 5*time.Second, time.Second)
	k := newTestPKI(t)
	pc := startQUICServer(t, k.serverTLS(nil), quicV2)

	sess, elapsed := connectOK(t, k.profile(pc.LocalAddr().String()))
	if v := sess.qconn.ConnectionState().Version; v != quic.Version1 {
		t.Fatalf("connected with QUIC %s, want version 1", v)
	}
	if elapsed < v1Delay {
		t.Fatalf("version 1 was tried before its delay (%v)", elapsed)
	}
	for _, v := range pc.seen() {
		if v == quicV2 {
			t.Fatal("a version 2 datagram passed the drop")
		}
	}
}

// The profile carries an ECH config the server does not know: an older
// server, or a rotated key. The handshake is made again without ECH, on both
// transports, and the session works.
func TestConnectRetriesWithoutECHWhenServerRejectsIt(t *testing.T) {
	k := newTestPKI(t)
	stale := newECHServer(t)
	pc := startQUICServer(t, k.serverTLS(nil), 0)
	sess, _ := connectOK(t, stale.use(k.profile(pc.LocalAddr().String())))
	if sess.qconn.ConnectionState().TLS.ECHAccepted {
		t.Fatal("QUIC session claims ECH was accepted")
	}

	addr := startTCPServer(t, k.serverTLS(nil), nil)
	p := stale.use(k.profile(addr.String()))
	p.Transport = "tcp"
	sess, _ = connectOK(t, p)
	if sess.qconn != nil || sess.tcpConn == nil {
		t.Fatal("TCP-only session is not on TCP")
	}
}

// A socket someone else opened (iOS) cannot be dialed again: there the
// rejection is reported, and the platform decides what to do next.
func TestConnectWithTCPConnReportsECHRejection(t *testing.T) {
	k := newTestPKI(t)
	addr := startTCPServer(t, k.serverTLS(nil), nil)
	conn, err := net.Dial("tcp", addr.String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = ConnectWithTCPConn(ctx, newECHServer(t).use(k.profile(addr.String())), nil, conn)
	var rej *tls.ECHRejectionError
	if !errors.As(err, &rej) {
		t.Fatalf("got %v, want ECHRejectionError", err)
	}
}

// echDroppingListener never answers a connection whose ClientHello offers
// ECH: a network that drops ECH instead of letting the server reject it.
type echDroppingListener struct{ net.Listener }

func (l *echDroppingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	// The client sends the ClientHello in two segments: read the whole record.
	first, rerr := readFirstRecord(c)
	if rerr == nil && clientHelloOffersECH(first) {
		return &blackholeConn{Conn: c}, nil
	}
	return &prefixConn{Conn: c, r: io.MultiReader(bytes.NewReader(first), c)}, nil
}

type prefixConn struct {
	net.Conn
	r io.Reader
}

func (c *prefixConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// blackholeConn reads what arrives and writes nothing back.
type blackholeConn struct {
	net.Conn
}

func (c *blackholeConn) Write(p []byte) (int, error) { return len(p), nil }

// A network that drops ECH does not keep the client from connecting: after
// echFallbackDelay a plain TLS connection is opened as well and wins.
func TestConnectFallsBackToPlainTLSWhenECHIsDropped(t *testing.T) {
	const echDelay = 600 * time.Millisecond
	shortenStartDelays(t, 200*time.Millisecond, 200*time.Millisecond, echDelay)
	k := newTestPKI(t)
	srv := newECHServer(t)
	addr := startTCPServer(t, k.serverTLS(srv.keys), func(ln net.Listener) net.Listener { return &echDroppingListener{ln} })
	silentUDPSamePort(t, addr)

	sess, elapsed := connectOK(t, srv.use(k.profile(addr.String())))
	if sess.qconn != nil || sess.tcpConn == nil {
		t.Fatalf("session is not on TCP: qconn %v tcp %v", sess.qconn, sess.tcpConn)
	}
	if elapsed < echDelay {
		t.Fatalf("connected in %v: the ECH handshakes were not dropped", elapsed)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("fallback took %v", elapsed)
	}
}

func TestProfileECH(t *testing.T) {
	k := newTestPKI(t)
	srv := newECHServer(t)
	p := k.profile("127.0.0.1:4433")
	srv.use(p)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString([]byte("hello"))} {
		p.ECH = bad
		err := p.Validate()
		if err == nil || !strings.Contains(err.Error(), "[tls].ech") {
			t.Errorf("%q: Validate returned %v", bad, err)
		}
	}

	// The TOML loader reads the same key.
	path := filepath.Join(t.TempDir(), "profile.toml")
	toml := "[server]\nserver = \"example.com:443\"\nserver_name = \"example.com\"\n[tls]\nca = \"ca.crt\"\nech = \"" +
		base64.StdEncoding.EncodeToString(srv.key.ConfigList) + "\"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ECH != base64.StdEncoding.EncodeToString(srv.key.ConfigList) {
		t.Fatalf("loaded ECH %q", got.ECH)
	}
}

// readFirstRecord reads the first TLS record of a connection, however many
// segments it arrives in.
func readFirstRecord(c net.Conn) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer c.SetReadDeadline(time.Time{})
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	for {
		n, err := c.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			return buf, err
		}
		if len(buf) >= 5 && len(buf) >= 5+int(binary.BigEndian.Uint16(buf[3:5])) {
			return buf, nil
		}
		if len(buf) > 1<<15 {
			return buf, nil
		}
	}
}

// clientHelloOffersECH walks the extensions of the ClientHello record in b.
func clientHelloOffersECH(b []byte) bool {
	if len(b) < 9+34 || b[0] != 22 || b[5] != 1 {
		return false
	}
	r := b[9+34:] // legacy_version, random
	if len(r) < 1 {
		return false
	}
	r = r[1+int(r[0]):] // session_id
	if len(r) < 2 {
		return false
	}
	r = r[2+int(binary.BigEndian.Uint16(r)):] // cipher_suites
	if len(r) < 1 {
		return false
	}
	r = r[1+int(r[0]):] // compression_methods
	if len(r) < 2 {
		return false
	}
	r = r[2:] // extensions length
	for len(r) >= 4 {
		typ, n := binary.BigEndian.Uint16(r), int(binary.BigEndian.Uint16(r[2:]))
		if typ == 0xfe0d {
			return true
		}
		if len(r) < 4+n {
			return false
		}
		r = r[4+n:]
	}
	return false
}
