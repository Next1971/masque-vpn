package clientcore

import (
	"testing"
	"time"
)

func TestJitteredTimingStaysInsideItsRange(t *testing.T) {
	var idleMin, idleMax, pingMin, pingMax time.Duration
	for i := 0; i < 2000; i++ {
		idle := jitteredIdleTimeout()
		ping := jitteredPingInterval()
		if idle < quicMinIdleTimeout || idle > quicMaxIdleTimeout {
			t.Fatalf("idle timeout %s outside %s..%s", idle, quicMinIdleTimeout, quicMaxIdleTimeout)
		}
		if ping < tcpMinPingInterval || ping > tcpMaxPingInterval {
			t.Fatalf("ping interval %s outside %s..%s", ping, tcpMinPingInterval, tcpMaxPingInterval)
		}
		if i == 0 || idle < idleMin {
			idleMin = idle
		}
		if idle > idleMax {
			idleMax = idle
		}
		if i == 0 || ping < pingMin {
			pingMin = ping
		}
		if ping > pingMax {
			pingMax = ping
		}
	}
	// The point is variety: the draws have to spread over the range.
	if idleMax-idleMin < (quicMaxIdleTimeout-quicMinIdleTimeout)/2 {
		t.Fatalf("idle timeouts do not spread: %s..%s", idleMin, idleMax)
	}
	if pingMax-pingMin < (tcpMaxPingInterval-tcpMinPingInterval)/2 {
		t.Fatalf("ping intervals do not spread: %s..%s", pingMin, pingMax)
	}
}

func TestKeepaliveStaysShorterThanTheShortestIdleTimeout(t *testing.T) {
	// The library pings every min(KeepAlivePeriod, idle/2); a keepalive that
	// did not get a chance to run before idle would drop live sessions.
	if quicKeepAlivePeriod >= quicMinIdleTimeout {
		t.Fatalf("keepalive %s not shorter than the shortest idle timeout %s", quicKeepAlivePeriod, quicMinIdleTimeout)
	}
	// TCP: several failed pings must add up to less than the server's idle
	// timeout, or a dead session is never noticed before the server acts.
	if time.Duration(tcpPingFailLimit)*tcpMaxPingInterval > 3*time.Minute {
		t.Fatalf("%d failed pings take longer than the server's idle timeout", tcpPingFailLimit)
	}
}
