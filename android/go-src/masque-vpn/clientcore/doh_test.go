package clientcore

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/http2"
)

// dohTestServer is a DNS-over-HTTPS server on TLS: both public resolver
// names are pointed at it. Every A question is answered with 203.0.113.1,
// every AAAA question with 2001:db8::1, anything else with an empty
// NOERROR. It returns the number of exchanges that reached it.
func dohTestServer(t *testing.T) *atomic.Int32 {
	t.Helper()
	root, caKey := mintCA(t)
	cert := mintLeaf(t, root, caKey, "cloudflare-dns.com", true)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http2.Server{}
	count := &atomic.Int32{}
	done := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/dns-message" {
			http.Error(w, "not dns", http.StatusBadRequest)
			return
		}
		query, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		count.Add(1)
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(dohTestAnswer(query))
	})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				s := tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}})
				_ = s.Handshake()
				srv.ServeConn(s, &http2.ServeConnOpts{Handler: handler})
			}()
		}
	}()

	pool := x509.NewCertPool()
	pool.AddCert(root)
	oldServers, oldDial, oldRoots := dohServers, dohDial, dohRoots
	dohServers = []dohServerSpec{{"cloudflare-dns.com", "127.0.0.1"}, {"dns.google", "127.0.0.1"}}
	dohDial = func(ctx context.Context, ip string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", ln.Addr().String())
	}
	dohRoots = pool
	t.Cleanup(func() {
		dohServers, dohDial, dohRoots = oldServers, oldDial, oldRoots
		ln.Close()
		<-done
	})
	return count
}

// dohTestAnswer turns a query into the answer dohTestServer gives.
func dohTestAnswer(query []byte) []byte {
	var m dnsmessage.Message
	if err := m.Unpack(query); err != nil {
		return query
	}
	m.Header.Response = true
	m.Header.RecursionAvailable = true
	m.Answers = nil
	for _, q := range m.Questions {
		h := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}
		switch q.Type {
		case dnsmessage.TypeA:
			h.Type = dnsmessage.TypeA
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AResource{A: [4]byte{203, 0, 113, 1}}})
		case dnsmessage.TypeAAAA:
			h.Type = dnsmessage.TypeAAAA
			var a [16]byte
			a[0], a[1], a[2], a[3], a[15] = 0x20, 0x01, 0x0d, 0xb8, 1
			m.Answers = append(m.Answers, dnsmessage.Resource{Header: h, Body: &dnsmessage.AAAAResource{AAAA: a}})
		}
	}
	out, err := m.Pack()
	if err != nil {
		return query
	}
	return out
}

func TestDoHResolverAnswersAAndAAAA(t *testing.T) {
	exchanges := dohTestServer(t)
	r := newDoHResolver(dohDial)
	// Several lookups: the A and AAAA questions of one go out in parallel,
	// and the later ones reuse the connection.
	for i := 0; i < 4; i++ {
		addrs, err := r.LookupIPAddr(context.Background(), "vpn.example.com")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, a := range addrs {
			got = append(got, a.IP.String())
		}
		if strings.Join(got, " ") != "2001:db8::1 203.0.113.1" && strings.Join(got, " ") != "203.0.113.1 2001:db8::1" {
			t.Fatalf("lookup %d: got %v", i, got)
		}
	}
	if n := exchanges.Load(); n < 8 {
		t.Fatalf("%d exchanges: the questions did not all travel over HTTPS", n)
	}
}

func TestResolveLookupFallsBackToTheSystemResolver(t *testing.T) {
	oldServers, oldDial := dohServers, dohDial
	// Nothing listens on that port: both resolvers refuse at once.
	dohServers = []dohServerSpec{{"cloudflare-dns.com", "127.0.0.1"}, {"dns.google", "127.0.0.1"}}
	dohDial = func(ctx context.Context, ip string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", "127.0.0.1:1")
	}
	t.Cleanup(func() { dohServers, dohDial = oldServers, oldDial })
	start := time.Now()
	ips, err := resolveLookup(context.Background(), "localhost", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) == 0 {
		t.Fatal("no addresses from the system resolver")
	}
	if time.Since(start) > dohTimeout {
		t.Fatalf("the fallback took %v", time.Since(start))
	}
}

func TestProfileLookup(t *testing.T) {
	k := newTestPKI(t)
	p := k.profile("127.0.0.1:4433")
	for _, bad := range []string{"dohs", "DoH"} {
		p.Lookup = bad
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "[server].lookup") {
			t.Errorf("%q: Validate returned %v", bad, err)
		}
	}
	for _, ok := range []string{"system", "doh", ""} {
		p.Lookup = ok
		if err := p.Validate(); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}

	// The TOML loader reads the same key.
	path := filepath.Join(t.TempDir(), "profile.toml")
	toml := "[server]\nserver = \"example.com:443\"\nserver_name = \"example.com\"\nlookup = \"system\"\n[tls]\nca = \"ca.crt\"\n"
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProfile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lookup != "system" {
		t.Fatalf("Lookup %q", got.Lookup)
	}
}
