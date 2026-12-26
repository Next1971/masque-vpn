package clientcore

import (
	"fmt"
	"net"
	"strings"
	"testing"
)

func TestDualDialAddrs(t *testing.T) {
	primary := &net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 4433}
	if got := dualDialAddrs(primary, 0); len(got) != 1 || got[0].Port != 4433 {
		t.Fatalf("no alt: %+v", got)
	}
	got := dualDialAddrs(primary, 2053)
	if len(got) != 2 || got[0].Port != 4433 || got[1].Port != 2053 {
		t.Fatalf("alt 2053: %+v", got)
	}
	if got[1].IP.String() != "1.2.3.4" {
		t.Fatalf("alt IP %s", got[1].IP)
	}
	if got := dualDialAddrs(primary, 4433); len(got) != 1 {
		t.Fatalf("same port should not race: %+v", got)
	}
}

func TestResolveDialAddrsLiteral(t *testing.T) {
	got, err := resolveDialAddrs("203.0.113.10:443", 0)
	if err != nil || len(got) != 1 || got[0].Port != 443 || got[0].IP.To4().String() != "203.0.113.10" {
		t.Fatalf("v4: %+v %v", got, err)
	}
	got, err = resolveDialAddrs("[2001:db8::1]:443", 2053)
	if err != nil || len(got) != 2 {
		t.Fatalf("v6+alt: %+v %v", got, err)
	}
	if got[0].IP.To16() == nil || got[0].IP.To4() != nil || got[0].Port != 443 || got[1].Port != 2053 {
		t.Fatalf("v6 ports: %+v", got)
	}
	if ServerHost("[2001:db8::1]:443") != "2001:db8::1" {
		t.Fatalf("ServerHost %q", ServerHost("[2001:db8::1]:443"))
	}
}

func TestListenUDPForFamily(t *testing.T) {
	c4, err := listenUDPFor(&net.UDPAddr{IP: net.IPv4(1, 2, 3, 4), Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	defer c4.Close()
	c6, err := listenUDPFor(&net.UDPAddr{IP: net.ParseIP("2001:db8::1"), Port: 443})
	if err != nil {
		t.Fatal(err)
	}
	defer c6.Close()
}

func TestValidateAltPort(t *testing.T) {
	if err := validateAltPort("h:4433", 0); err != nil {
		t.Fatal(err)
	}
	if err := validateAltPort("h:4433", 2053); err != nil {
		t.Fatal(err)
	}
	if err := validateAltPort("h:4433", 4433); err == nil {
		t.Fatal("same port")
	}
	if err := validateAltPort("h:4433", 70000); err == nil {
		t.Fatal("range")
	}
}

func TestHopPortsComeFirst(t *testing.T) {
	k := newTestPKI(t)
	p := k.profile("203.0.113.10:443")
	p.AltPort = 2053
	p.HopPorts = "20000-29999"
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	addrs, err := resolveDialAddrsLookup(p.Server, p.AltPort, p.HopPorts, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range addrs {
		got = append(got, a.String())
	}
	hop := addrs[0].Port
	if hop < 20000 || hop > 29999 {
		t.Fatalf("the first address is not from the range: %v", got)
	}
	if want := hop; strings.Join(got, " ") != fmt.Sprintf("203.0.113.10:%d 203.0.113.10:443 203.0.113.10:2053", want) {
		t.Fatalf("got %v", got)
	}
	if n := hopWave(p, addrs); n != 1 {
		t.Fatalf("hopWave = %d, want 1", n)
	}
	// Without a range the list is as before, and nothing counts as the wave.
	plain, _ := resolveDialAddrsLookup(p.Server, p.AltPort, "", "")
	if n := hopWave(p, plain); n != 0 {
		t.Fatalf("hopWave on the plain list = %d", n)
	}
	again, _ := resolveDialAddrsLookup(p.Server, p.AltPort, p.HopPorts, "")
	if len(again) != 3 || again[1].String() != "203.0.113.10:443" {
		t.Fatalf("second draw: %v", again)
	}
}

func TestProfileHopPorts(t *testing.T) {
	p := newTestPKI(t).profile("example.com:443")
	for _, bad := range []string{"20000", "29999-20000", "0-5", "1-65536", "400-500", "20000-29999-1"} {
		p.HopPorts = bad
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "[server].hop_ports") {
			t.Errorf("%q: Validate returned %v", bad, err)
		}
	}
	for _, ok := range []string{"", "20000-29999", "20000-20000"} {
		p.HopPorts = ok
		if err := p.Validate(); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
}

// closedUDPPort returns a local UDP port nothing listens on.
func closedUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	return port
}

// The server answers only on a port of the range: the connection goes there.
func TestConnectThroughHopRange(t *testing.T) {
	k := newTestPKI(t)
	pc := startQUICServer(t, k.serverTLS(nil), 0)
	server := pc.LocalAddr().(*net.UDPAddr).Port
	p := k.profile(fmt.Sprintf("127.0.0.1:%d", closedUDPPort(t)))
	p.Transport = "udp"
	p.HopPorts = fmt.Sprintf("%d-%d", server, server)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	sess, _ := connectOK(t, p)
	if sess.qconn == nil || !strings.HasSuffix(sess.qconn.RemoteAddr().String(), fmt.Sprintf(":%d", server)) {
		t.Fatalf("not connected through the range: %v", sess.TransportName())
	}
}

// Nothing answers on the range: the profile port takes over after
// hopFallbackDelay. (A dial on a closed UDP port does not fail by itself:
// the handshake waits for its timeout, as it does on a blocked port.)
func TestConnectFallsBackFromHopRange(t *testing.T) {
	k := newTestPKI(t)
	pc := startQUICServer(t, k.serverTLS(nil), 0)
	p := k.profile(pc.LocalAddr().String())
	p.Transport = "udp"
	closed := closedUDPPort(t)
	p.HopPorts = fmt.Sprintf("%d-%d", closed, closed)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	sess, elapsed := connectOK(t, p)
	if sess.qconn == nil || elapsed < hopFallbackDelay/2 || elapsed > 2*hopFallbackDelay {
		t.Fatalf("transport %s after %v", sess.TransportName(), elapsed)
	}
}
