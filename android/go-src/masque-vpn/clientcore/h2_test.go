package clientcore

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"testing"
	"time"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// A local HTTP/2 server on plain TLS, to exercise h2Conn without uTLS.
func h2TestServer(t *testing.T, h http.HandlerFunc) (addr string, stop func()) {
	t.Helper()
	_, addr, stop = h2TestServerFor(t, "127.0.0.1", h)
	return addr, stop
}

// h2TestServerFor is h2TestServer with a certificate for name; it also
// returns the CA that signed it.
func h2TestServerFor(t *testing.T, name string, h http.HandlerFunc) (ca *x509.Certificate, addr string, stop func()) {
	t.Helper()
	ca, caKey := mintCA(t)
	cert := mintLeaf(t, ca, caKey, name, true)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http2.Server{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				// net/http would have done this before serving.
				_ = c.(*tls.Conn).Handshake()
				srv.ServeConn(c, &http2.ServeConnOpts{Handler: h})
			}()
		}
	}()
	return ca, ln.Addr().String(), func() { ln.Close(); <-done }
}

func TestH2ConnConnectStream(t *testing.T) {
	echo := make(chan []byte, 16)
	addr, stop := h2TestServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Logf("server saw %s %s %s :protocol=%q capsule=%q ua=%q", r.Method, r.Host, r.URL.Path, r.Header.Get(":protocol"), r.Header.Get("Capsule-Protocol"), r.Header.Get("User-Agent"))
		w.Header().Set("Capsule-Protocol", "?1")
		bw := bufio.NewWriter(w)
		bw.Write([]byte{0x00, 0x03, 0x01, 0x02, 0x03})
		bw.Flush()
		// The library buffers small writes until the handler flushes.
		w.(http.Flusher).Flush()
		buf := make([]byte, 4096)
		for {
			n, err := r.Body.Read(buf)
			if n > 0 {
				echo <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	})
	defer stop()
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := newH2Conn(conn)
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.request([]hpack.HeaderField{
		{Name: ":method", Value: "CONNECT"}, {Name: ":protocol", Value: "connect-ip"},
		{Name: ":scheme", Value: "https"}, {Name: ":authority", Value: addr}, {Name: ":path", Value: "/vpn"},
		{Name: "capsule-protocol", Value: "?1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, _, err := s.status(ctx)
	if err != nil || st != "200" {
		t.Fatalf("status %q err %v", st, err)
	}
	first := make([]byte, 5)
	if _, err := io.ReadFull(s, first); err != nil {
		t.Fatal(err)
	}
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	// A body larger than the default window: flow control has to let it through.
	big := make([]byte, 300000)
	if n, err := s.Write(big); err != nil || n != len(big) {
		t.Fatalf("write %d %v", n, err)
	}
	got := 0
	for got < len(big) {
		select {
		case b := <-echo:
			got += len(b)
		case <-ctx.Done():
			t.Fatalf("echo stalled at %d", got)
		}
	}
	if err := s.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	s.Close()
	c.Close()
}

// The same server answered by the library's own client: a check that the
// server side of the test is not what blocks the response.
func TestH2TestServerAnswersLibraryClient(t *testing.T) {
	addr, stop := h2TestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})
	defer stop()
	conn, err := tls.Dial("tcp", addr, &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	tr := &http2.Transport{}
	cc, err := tr.NewClientConn(conn)
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://"+addr+"/", nil)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatalf("library client: %v", err)
	}
	resp.Body.Close()
}
