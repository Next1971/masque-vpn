package clientcore

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"golang.zx2c4.com/wireguard/tun"
)

// Connection attempts start in this order. One that has not finished when
// the next is due stays in the race: the first finished handshake wins and
// the others are closed. On a working path only the first is ever made.
var (
	// quicVersionStartDelay is how long the preferred QUIC version has
	// before the other one is tried on a second socket, for networks whose
	// middleboxes pass only one of the two.
	quicVersionStartDelay = time.Second
	// tcpStartDelay is how long QUIC has in automatic mode before TCP is
	// opened, for networks that drop UDP. A probe used to cost a round trip
	// on every connect, and had a signature of its own.
	tcpStartDelay = 1200 * time.Millisecond
	// echFallbackDelay is how long ECH handshakes have before a plain TLS
	// connection is opened as well, for networks that drop ECH.
	echFallbackDelay = 4 * time.Second
)

// QUIC version preference of a dial: the first opens the connection, the
// next follow a Version Negotiation. Version 2 goes first where a censor
// that parses QUIC is known to look for version 1 only.
var (
	quicVersions = []quic.Version{quic.Version2, quic.Version1}
	quicVersion1 = []quic.Version{quic.Version1}
)

// transport is a finished transport handshake: a QUIC connection, or TCP
// with TLS done and HTTP/2 ready. The CONNECT-IP session is opened on the
// winner of the race only.
type transport interface {
	// session opens CONNECT-IP on the transport.
	session(ctx context.Context, p *Profile, dev tun.Device) (*Session, error)
	// abort closes the transport without opening a session.
	abort()
}

type dialKind int

const (
	kindQUIC2 dialKind = iota
	kindQUIC1
	kindTCP
	kindTCPNoECH
)

// dialCandidate is one connection attempt, started delay after the race began.
type dialCandidate struct {
	kind  dialKind
	name  string
	delay time.Duration
	dial  func(ctx context.Context) (transport, error)
}

// dialCandidates is the start order for a transport mode.
func dialCandidates(mode string, ech bool) []dialCandidate {
	var c []dialCandidate
	if mode != "tcp" {
		c = append(c,
			dialCandidate{kind: kindQUIC2, name: "QUIC v2"},
			dialCandidate{kind: kindQUIC1, name: "QUIC v1", delay: quicVersionStartDelay},
		)
	}
	if mode != "udp" {
		tcpDelay := tcpStartDelay
		if mode == "tcp" {
			tcpDelay = 0
		}
		c = append(c, dialCandidate{kind: kindTCP, name: "TCP", delay: tcpDelay})
		if ech {
			c = append(c, dialCandidate{kind: kindTCPNoECH, name: "TCP without ECH", delay: echFallbackDelay})
		}
	}
	return c
}

// connectDials are the connection attempts of one Connect, in start order.
func connectDials(mode string, p *Profile, addrs []*net.UDPAddr, tlsConf *tls.Config) []dialCandidate {
	cands := dialCandidates(mode, hasECH(tlsConf))
	for i := range cands {
		switch cands[i].kind {
		case kindQUIC2:
			cands[i].dial = func(ctx context.Context) (transport, error) {
				leg, err := raceQUIC(ctx, p, addrs, tlsConf, quicVersions)
				return legOrError(leg, err)
			}
		case kindQUIC1:
			cands[i].dial = func(ctx context.Context) (transport, error) {
				leg, err := raceQUIC(ctx, p, addrs, tlsConf, quicVersion1)
				return legOrError(leg, err)
			}
		case kindTCP:
			cands[i].dial = func(ctx context.Context) (transport, error) {
				return dialTCP(ctx, p, addrs, tlsConf)
			}
		case kindTCPNoECH:
			cands[i].dial = func(ctx context.Context) (transport, error) {
				return dialTCP(ctx, p, addrs, withoutECH(tlsConf))
			}
		}
	}
	return cands
}

// legOrError hands a QUIC leg to the race without ever wrapping a nil one.
func legOrError(leg *quicLeg, err error) (transport, error) {
	if err != nil {
		return nil, err
	}
	return leg, nil
}

// raceDials starts every candidate at its delay and returns the first
// transport whose handshake completes. The others are closed as they finish.
func raceDials(ctx context.Context, cands []dialCandidate) (transport, error) {
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	won := false
	type result struct {
		t   transport
		err error
	}
	results := make(chan result, len(cands))
	for _, c := range cands {
		go func(c dialCandidate) {
			var res result
			if c.delay > 0 {
				timer := time.NewTimer(c.delay)
				select {
				case <-timer.C:
				case <-rctx.Done():
					timer.Stop()
					res.err = rctx.Err()
				}
			}
			if res.err == nil {
				res.t, res.err = c.dial(rctx)
				mu.Lock()
				lost := won || rctx.Err() != nil
				if res.err == nil && !lost {
					won = true
				}
				mu.Unlock()
				if lost && res.t != nil {
					res.t.abort()
					res.t = nil
					res.err = context.Canceled
				}
			}
			results <- res
		}(c)
	}

	var errs []error
	for range cands {
		r := <-results
		if r.t != nil {
			cancel()
			return r.t, nil
		}
		if r.err != nil && !errors.Is(r.err, context.Canceled) {
			errs = append(errs, r.err)
		}
	}
	if err := ctx.Err(); err != nil {
		errs = append(errs, err)
	}
	return nil, fmt.Errorf("could not connect to the server: %w", errors.Join(errs...))
}
