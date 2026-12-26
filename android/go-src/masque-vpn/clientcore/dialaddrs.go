package clientcore

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"
)

const dnsLookupTimeout = 8 * time.Second

// hopFallbackDelay is how long a port drawn from the range is dialed alone
// before the profile ports join in: a range that is blocked outright costs
// this much once per connection.
const hopFallbackDelay = 3 * time.Second

// resolveDialAddrs turns [server].server plus optional alt_port into concrete
// UDP endpoints. A hostname yields every A and AAAA; IPv6 is listed first so
// a single-address path prefers QUIC over IPv6 when DNS has AAAA. The name is
// looked up as the profile's [server].lookup says.
func resolveDialAddrs(server string, altPort int) ([]*net.UDPAddr, error) {
	return resolveDialAddrsLookup(server, altPort, "", "")
}

func resolveDialAddrsLookup(server string, altPort int, hopPorts, lookup string) ([]*net.UDPAddr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), dnsLookupTimeout)
	defer cancel()
	return resolveDialAddrsCtx(ctx, server, altPort, hopPorts, lookup)
}

// resolveDialAddrsCtx lists the hop range's addresses first, one drawn port
// per address, and then the profile ports.
func resolveDialAddrsCtx(ctx context.Context, server string, altPort int, hopPorts, lookup string) ([]*net.UDPAddr, error) {
	host, portStr, err := net.SplitHostPort(server)
	if err != nil {
		return nil, fmt.Errorf("server %q: %w", server, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("server %q: invalid port", server)
	}

	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		if _, ok := ctx.Deadline(); !ok {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, dnsLookupTimeout)
			defer cancel()
		}
		got, lerr := resolveLookup(ctx, host, lookup)
		if lerr != nil {
			return nil, fmt.Errorf("lookup %q: %w", host, lerr)
		}
		ips = got
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no addresses for %q", host)
	}

	sort.SliceStable(ips, func(i, j int) bool {
		return ipIs6(ips[i]) && !ipIs6(ips[j])
	})

	ports := []int{port}
	if altPort >= 1 && altPort <= 65535 && altPort != port {
		ports = append(ports, altPort)
	}
	first, last, err := parseHopPorts(hopPorts)
	if err != nil {
		return nil, err
	}

	var addrs []net.IP
	for _, ip := range ips {
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		addrs = append(addrs, ip)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no dial addresses for %q", server)
	}

	seen := make(map[string]struct{})
	var out []*net.UDPAddr
	if first > 0 {
		// One port for the connection, so that its fallback attempts are
		// not told apart by their addresses.
		port := first + rand.IntN(last-first+1)
		for _, ip := range addrs {
			a := &net.UDPAddr{IP: ip, Port: port}
			seen[a.String()] = struct{}{}
			out = append(out, a)
		}
	}
	for _, ip := range addrs {
		for _, p := range ports {
			a := &net.UDPAddr{IP: ip, Port: p}
			if _, ok := seen[a.String()]; ok {
				continue
			}
			seen[a.String()] = struct{}{}
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no dial addresses for %q", server)
	}
	return out, nil
}

// parseHopPorts reads "FIRST-LAST"; no range is 0, 0.
func parseHopPorts(s string) (first, last int, err error) {
	if s == "" {
		return 0, 0, nil
	}
	a, b, ok := strings.Cut(s, "-")
	f, errA := strconv.Atoi(a)
	l, errB := strconv.Atoi(b)
	if !ok || errA != nil || errB != nil || f < 1 || l > 65535 || f > l {
		return 0, 0, fmt.Errorf("profile: [server].hop_ports %q must be a port range FIRST-LAST", s)
	}
	return f, l, nil
}

// validateHopPorts is what the profile check calls: the range must not hold
// the server's own port.
func validateHopPorts(server, hopPorts string) error {
	first, last, err := parseHopPorts(hopPorts)
	if err != nil || first == 0 {
		return err
	}
	_, portStr, err := net.SplitHostPort(server)
	port, _ := strconv.Atoi(portStr)
	if err == nil && port >= first && port <= last {
		return fmt.Errorf("profile: [server].hop_ports %q must not include the server port %d", hopPorts, port)
	}
	return nil
}

// hopWave is how many of addrs belong to the range: resolveDialAddrsCtx
// puts them first, one drawn port per address, and the profile ports after
// them. Zero when the list was not made that way.
func hopWave(p *Profile, addrs []*net.UDPAddr) int {
	first, last, err := parseHopPorts(p.HopPorts)
	if err != nil || first == 0 || len(addrs) < 2 {
		return 0
	}
	wave := 0
	for i, a := range addrs {
		if a == nil {
			return 0
		}
		in := a.Port >= first && a.Port <= last
		if i == 0 && !in {
			return 0
		}
		if in {
			wave++
		}
	}
	if wave == len(addrs) {
		return 0
	}
	return wave
}

func ipIs6(ip net.IP) bool {
	return ip != nil && ip.To4() == nil && ip.To16() != nil
}

// listenUDPFor opens a UDP socket in the same address family as dst.
// An IPv4-only wildcard cannot send to an IPv6 QUIC peer.
func listenUDPFor(dst *net.UDPAddr) (*net.UDPConn, error) {
	if dst == nil || dst.IP == nil {
		return nil, fmt.Errorf("listen UDP: missing destination")
	}
	if dst.IP.To4() != nil {
		return net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	}
	return net.ListenUDP("udp6", &net.UDPAddr{IP: net.IPv6unspecified})
}

// ServerHost is the host part of a profile or DialAddr (IPv6-safe).
func ServerHost(server string) string {
	host, _, err := net.SplitHostPort(server)
	if err != nil {
		return server
	}
	return host
}
