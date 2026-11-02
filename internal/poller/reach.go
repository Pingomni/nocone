package poller

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"
	"time"

	probing "github.com/prometheus-community/pro-bing"
)

// tcpProbePorts are tried when ICMP isn't permitted for this process.
var tcpProbePorts = []int{22, 80, 443, 23, 8291}

// Probe reports whether a host answers at all, and how fast. ICMP is preferred. Without the
// privilege for it, a TCP connection attempt also proves the host is alive, even when refused.
func Probe(ctx context.Context, host string) (bool, time.Duration) {
	if up, rtt, ok := probeICMP(ctx, host); ok {
		return up, rtt
	}
	return probeTCP(ctx, host)
}

func probeICMP(ctx context.Context, host string) (up bool, rtt time.Duration, permitted bool) {
	for _, privileged := range []bool{false, true} {
		pinger, err := probing.NewPinger(host)
		if err != nil {
			return false, 0, true // the name doesn't resolve, so nothing else would work either
		}
		pinger.Count = 3
		pinger.Interval = 200 * time.Millisecond
		pinger.Timeout = 2 * time.Second
		pinger.SetPrivileged(privileged)
		err = pinger.RunWithContext(ctx)
		if err != nil {
			continue // not allowed in this mode
		}
		stats := pinger.Statistics()
		return stats.PacketsRecv > 0, stats.AvgRtt, true
	}
	return false, 0, false
}

func probeTCP(ctx context.Context, host string) (bool, time.Duration) {
	type result struct {
		up  bool
		rtt time.Duration
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	results := make(chan result, len(tcpProbePorts))
	for _, port := range tcpProbePorts {
		go func() {
			start := time.Now()
			var d net.Dialer
			conn, err := d.DialContext(probeCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
			if err == nil {
				conn.Close()
				results <- result{true, time.Since(start)}
				return
			}
			results <- result{errors.Is(err, syscall.ECONNREFUSED), time.Since(start)}
		}()
	}
	for range tcpProbePorts {
		if r := <-results; r.up {
			return true, r.rtt
		}
	}
	return false, 0
}
