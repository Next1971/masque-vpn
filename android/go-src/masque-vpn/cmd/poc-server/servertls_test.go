package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Next1971/masque-vpn/internal/echconfig"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	"golang.org/x/net/http2"
)

func echKeysOf(t *testing.T, publicName string) (*echconfig.Key, []tls.EncryptedClientHelloKey) {
	t.Helper()
	key, err := echconfig.Generate(publicName)
	if err != nil {
		t.Fatal(err)
	}
	return key, []tls.EncryptedClientHelloKey{{Config: key.Config, PrivateKey: key.Private.Bytes(), SendAsRetry: true}}
}

// writeKeyPair stores a minted certificate where the server reads it.
func writeKeyPair(t *testing.T, certPath, keyPath string, cert tls.Certificate, mtime time.Time) {
	t.Helper()
	keyDER, err := x509.MarshalECPrivateKey(cert.PrivateKey.(*ecdsa.PrivateKey))
	if err != nil {
		t.Fatal(err)
	}
	for path, block := range map[string]*pem.Block{
		certPath: {Type: "CERTIFICATE", Bytes: cert.Certificate[0]},
		keyPath:  {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		if !mtime.IsZero() {
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// testServerTLS is the TLS configuration run() builds: the certificate on
// disk, clients signed by ca, and ECH when ech is set.
func testServerTLS(t *testing.T, ca *x509.Certificate, caKey crypto.PrivateKey, ech []tls.EncryptedClientHelloKey) (*x509.CertPool, *tls.Config) {
	t.Helper()
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "masque.test", true), time.Time{})
	certs, err := newCertReloader(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return pool, serverTLS(certs, pool, ech)
}

func startTCPServer(t *testing.T, tlsConf *tls.Config, pool *x509.CertPool) net.Addr {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go serveTCP(ctx, ln, tlsConf, tcpConnect{
		blocked:   map[string]struct{}{},
		clientCAs: pool,
		assign:    netip.MustParsePrefix("10.8.0.2/32"),
		route:     netip.MustParsePrefix("0.0.0.0/0"),
		live:      &sessionIndex{byCN: make(map[string]clientLink)},
	})
	return ln.Addr()
}

func startQUICServer(t *testing.T, tlsConf *tls.Config) *net.UDPAddr {
	t.Helper()
	udpConn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udpConn.Close() })
	ln, err := quic.ListenEarly(udpConn, http3.ConfigureTLSConfig(tlsConf), &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	mux := http.NewServeMux()
	mux.HandleFunc("/vpn", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	go func() { _ = (&http3.Server{Handler: mux}).ServeListener(ln) }()
	return udpConn.LocalAddr().(*net.UDPAddr)
}

// connectTunnel opens the HTTP/2 CONNECT-IP call and returns its status.
func connectTunnel(t *testing.T, tr *http2.Transport, addr net.Addr) (int, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodConnect, "https://"+addr.String()+"/vpn", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = -1
	req.Header[":protocol"] = []string{h2ConnectProtocol}
	req.Header.Set(h2CapsuleHeader, h2CapsuleValue)
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// clientSeen is what a client observed during its handshakes.
type clientSeen struct {
	authorities int // CA names in the CertificateRequest
	ech         []bool
}

// tlsClient is a TLS client configuration for masque.test: it trusts pool,
// presents a certificate from ca when asked, and offers echList when set.
func tlsClient(pool *x509.CertPool, cert *tls.Certificate, echList []byte, seen *clientSeen) *tls.Config {
	conf := &tls.Config{RootCAs: pool, ServerName: "masque.test"}
	if cert != nil {
		conf.GetClientCertificate = func(cri *tls.CertificateRequestInfo) (*tls.Certificate, error) {
			if seen != nil {
				seen.authorities += len(cri.AcceptableCAs)
			}
			return cert, nil
		}
	}
	conf.VerifyConnection = func(cs tls.ConnectionState) error {
		if seen != nil {
			seen.ech = append(seen.ech, cs.ECHAccepted)
		}
		return nil
	}
	if len(echList) > 0 {
		conf.MinVersion = tls.VersionTLS13
		conf.EncryptedClientHelloConfigList = echList
	}
	return conf
}

func TestServerTLSHidesCANameAndRequiresClientCert(t *testing.T) {
	ca, caKey := mintCA(t)
	pool, conf := testServerTLS(t, ca, caKey, nil)
	addr := startTCPServer(t, tcpTLSConfig(conf), pool)

	good := mintLeaf(t, ca, caKey, "masque-client-1", false)
	seen := &clientSeen{}
	tr := &http2.Transport{TLSClientConfig: tlsClient(pool, &good, nil, seen)}
	if status, err := connectTunnel(t, tr, addr); err != nil || status != http.StatusOK {
		t.Fatalf("tunnel status %d err %v", status, err)
	}
	if seen.authorities != 0 {
		t.Fatalf("CertificateRequest named %d authorities", seen.authorities)
	}

	// Control: the same client does see the CA name when a server uses
	// tls.Config.ClientCAs, so the empty result above is not a blind spot.
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "masque.test", true), time.Time{})
	controlCert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	control := startTCPServer(t, &tls.Config{
		Certificates: []tls.Certificate{controlCert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequestClientCert,
	}, pool)
	controlSeen := &clientSeen{}
	controlTr := &http2.Transport{TLSClientConfig: tlsClient(pool, &good, nil, controlSeen)}
	if _, err := connectTunnel(t, controlTr, control); err != nil {
		t.Fatal(err)
	}
	if controlSeen.authorities == 0 {
		t.Fatal("control server with ClientCAs sent no authority names")
	}

	// A visitor without a certificate still gets the cover page.
	visitor := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: pool, ServerName: "masque.test",
	}}}
	resp, err := visitor.Get("https://" + addr.String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "<h1>Notes</h1>") {
		t.Fatalf("visitor status %d body %q", resp.StatusCode, body)
	}
}

func TestQUICServerTLS(t *testing.T) {
	ca, caKey := mintCA(t)
	ech, echKeys := echKeysOf(t, "masque.test")
	pool, conf := testServerTLS(t, ca, caKey, echKeys)
	addr := startQUICServer(t, conf)

	dial := func(cert *tls.Certificate, echList []byte, seen *clientSeen) (*quic.Conn, error) {
		pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		tlsConf := tlsClient(pool, cert, echList, seen)
		tlsConf.NextProtos = []string{http3.NextProtoH3}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return quic.Dial(ctx, pc, addr, tlsConf, &quic.Config{HandshakeIdleTimeout: 5 * time.Second})
	}
	good := mintLeaf(t, ca, caKey, "masque-client-1", false)
	otherCA, otherKey := mintCA(t)
	foreign := mintLeaf(t, otherCA, otherKey, "someone-else", false)
	stale, _ := echKeysOf(t, "masque.test")

	seen := &clientSeen{}
	conn, err := dial(&good, ech.ConfigList, seen)
	if err != nil {
		t.Fatalf("ECH + certificate: %v", err)
	}
	conn.CloseWithError(0, "")
	if len(seen.ech) != 1 || !seen.ech[0] {
		t.Errorf("ECH accepted %v, want [true]", seen.ech)
	}
	if seen.authorities != 0 {
		t.Errorf("CertificateRequest named %d authorities", seen.authorities)
	}

	seen = &clientSeen{}
	conn, err = dial(&good, nil, seen)
	if err != nil {
		t.Fatalf("plain + certificate: %v", err)
	}
	conn.CloseWithError(0, "")
	if len(seen.ech) != 1 || seen.ech[0] {
		t.Errorf("ECH accepted %v, want [false]", seen.ech)
	}

	// TLS 1.3 lets the client finish before the server has looked at its
	// certificate, so the rejection arrives as the connection being closed
	// right after the handshake.
	rejected := func(cert *tls.Certificate) {
		conn, err := dial(cert, nil, nil)
		if err != nil {
			return
		}
		defer conn.CloseWithError(0, "")
		select {
		case <-conn.Context().Done():
		case <-time.After(3 * time.Second):
			t.Errorf("CN %s stayed connected", cert.Certificate[0])
		}
	}
	rejected(nil)
	rejected(&foreign)
	_, err = dial(&good, stale.ConfigList, nil)
	var rej *tls.ECHRejectionError
	if !errors.As(err, &rej) {
		t.Fatalf("stale ECH config: got %v, want ECHRejectionError", err)
	}
	if string(rej.RetryConfigList) != string(ech.ConfigList) {
		t.Fatalf("retry configs %x do not match the server's", rej.RetryConfigList)
	}
}

func TestTCPWithECH(t *testing.T) {
	ca, caKey := mintCA(t)
	ech, echKeys := echKeysOf(t, "masque.test")
	pool, conf := testServerTLS(t, ca, caKey, echKeys)
	addr := startTCPServer(t, tcpTLSConfig(conf), pool)
	stale, _ := echKeysOf(t, "masque.test")

	good := mintLeaf(t, ca, caKey, "masque-client-1", false)
	tunnel := func(echList []byte, seen *clientSeen) (int, error) {
		conf := tlsClient(pool, &good, echList, seen)
		conf.NextProtos = []string{"h2"}
		return connectTunnel(t, &http2.Transport{TLSClientConfig: conf}, addr)
	}
	seen := &clientSeen{}
	if status, err := tunnel(ech.ConfigList, seen); err != nil || status != http.StatusOK {
		t.Fatalf("ECH tunnel status %d err %v", status, err)
	}
	if len(seen.ech) != 1 || !seen.ech[0] {
		t.Errorf("ECH accepted %v, want [true]", seen.ech)
	}
	seen = &clientSeen{}
	if status, err := tunnel(nil, seen); err != nil || status != http.StatusOK {
		t.Fatalf("plain tunnel status %d err %v", status, err)
	}
	if len(seen.ech) != 1 || seen.ech[0] {
		t.Errorf("ECH accepted %v, want [false]", seen.ech)
	}
	_, err := tunnel(stale.ConfigList, nil)
	var rej *tls.ECHRejectionError
	if !errors.As(err, &rej) {
		t.Fatalf("stale ECH config: got %v, want ECHRejectionError", err)
	}
}

func TestWriteAndLoadECH(t *testing.T) {
	dir := t.TempDir()
	configFile, keyFile := filepath.Join(dir, "echconfig.der"), filepath.Join(dir, "ech.key")
	if err := writeECH("masque.test", dir); err != nil {
		t.Fatal(err)
	}
	keys, err := loadECHKeys(configFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || !keys[0].SendAsRetry {
		t.Fatalf("loaded %+v", keys)
	}
	if name, _ := echconfig.PublicName(keys[0].Config); name != "masque.test" {
		t.Fatalf("public name %q", name)
	}
	der, err := os.ReadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := echconfig.ValidateList(der); err != nil {
		t.Fatalf("client profile would get an unusable list: %v", err)
	}

	// A second run keeps the first key: profiles already carry its config.
	if err := writeECH("masque.test", dir); err == nil {
		t.Fatal("replaced an existing ECH key")
	}
	again, err := loadECHKeys(configFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(keys[0].Config, again[0].Config) {
		t.Fatal("ECH config changed")
	}

	// A key that does not belong to the config is refused.
	if err := writeECH("masque.test", filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if _, err := loadECHKeys(configFile, filepath.Join(dir, "other", "ech.key")); err == nil {
		t.Fatal("accepted an ECH config that does not belong to the key")
	}
	if err := writeECH("198.51.100.7", filepath.Join(dir, "ip")); err == nil {
		t.Fatal("accepted an IP address as the public name")
	}
}

func TestCertReloaderFollowsRenewal(t *testing.T) {
	ca, caKey := mintCA(t)
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	issued := time.Now().Add(-time.Hour)
	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "first.test", true), issued)
	r, err := newCertReloader(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	served := func(want string) {
		t.Helper()
		r.checked = time.Time{} // past the once-a-minute throttle
		cert, err := r.GetCertificate(nil)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		if got := leaf.Subject.CommonName; got != want {
			t.Fatalf("serving %q, want %q", got, want)
		}
	}
	served("first.test")

	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "second.test", true), issued.Add(time.Minute))
	served("second.test")

	// A renewal that is still being written leaves the previous pair in service.
	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "third.test", true), issued.Add(2*time.Minute))
	if err := os.WriteFile(keyPath, []byte("half written"), 0o600); err != nil {
		t.Fatal(err)
	}
	served("second.test")

	writeKeyPair(t, certPath, keyPath, mintLeaf(t, ca, caKey, "third.test", true), issued.Add(3*time.Minute))
	served("third.test")
}

func TestCoverProxyServesSite(t *testing.T) {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "cover-site host="+r.Host+" path="+r.URL.Path+" from="+r.Header.Get("X-Forwarded-For"))
	}))
	defer site.Close()
	cover, err := newCoverProxy(site.URL)
	if err != nil {
		t.Fatal(err)
	}
	h := tcpConnect{cover: cover}
	request := func(method, host, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://"+host+path, nil)
		req.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	// The visitor's Host reaches the origin unchanged, by name or by IP, so
	// the origin serves the site it would have served without the VPN.
	for host, want := range map[string]string{
		"m1.example.com": "cover-site host=m1.example.com path=/about.html from=192.0.2.1",
		"198.51.100.7":   "cover-site host=198.51.100.7 path=/about.html from=192.0.2.1",
	} {
		if w := request(http.MethodGet, host, "/about.html"); w.Code != http.StatusOK || w.Body.String() != want {
			t.Errorf("%s: proxied status %d body %q, want %q", host, w.Code, w.Body.String(), want)
		}
	}
	if w := request(http.MethodConnect, "m1.example.com", "/"); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("CONNECT status %d", w.Code)
	}
	if _, err := newCoverProxy("127.0.0.1:8080"); err == nil {
		t.Fatal("cover_proxy without a scheme was accepted")
	}
}

func TestConfigValidatesECHAndCover(t *testing.T) {
	base := `
[server]
bind = "[::]:4433"
server_name = "masque.test"
[tls]
cert = "server.crt"
key = "server.key"
[tun]
name = "masque0"
[network]
tun_addr = "10.8.0.1/24"
pool_cidr = "10.8.0.0/24"
`
	for _, tc := range []struct{ extra, wantErr string }{
		{`ech_config = "ech.der"` + "\n", "must be set together"},
		{`ech_key = "ech.key"` + "\n", "must be set together"},
		{`cover_proxy = "127.0.0.1:8080"` + "\n", "http:// or https://"},
		{`ech_config = "ech.der"` + "\n" + `ech_key = "ech.key"` + "\n" + `cover_proxy = "http://127.0.0.1:8080"` + "\n", ""},
	} {
		path := filepath.Join(t.TempDir(), "config.toml")
		// The extra keys belong to [tls]: put them right after its opening.
		body := strings.Replace(base, "[tls]\n", "[tls]\n"+tc.extra, 1)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadConfig(path)
		if tc.wantErr == "" {
			if err != nil {
				t.Fatalf("valid config rejected: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("LoadConfig error %v, want it to contain %q", err, tc.wantErr)
		}
	}
}
