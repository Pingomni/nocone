package poller

import (
	"context"
	"errors"
	"github.com/Pingomni/nocone/internal/netguard"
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
	host, err := netguard.Target(ctx, host)
	if err != nil {
		return false, 0
	}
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

const pingCount = 5

// PingResult is several pings to one host.
type PingResult struct {
	Up bool
	// Measured is false when ICMP isn't allowed and a TCP connection showed the host is there, which
	// says nothing about loss.
	Measured              bool
	Loss                  float64
	Avg, Min, Max, Jitter time.Duration
}

// Ping sends a short burst, to measure loss and steadiness as well as whether the host answers.
func Ping(ctx context.Context, host string) PingResult {
	host, err := netguard.Target(ctx, host)
	if err != nil {
		return PingResult{Measured: true, Loss: 100}
	}
	for _, privileged := range []bool{false, true} {
		pinger, err := probing.NewPinger(host)
		if err != nil {
			return PingResult{Measured: true, Loss: 100}
		}
		pinger.Count = pingCount
		pinger.Interval = 200 * time.Millisecond
		pinger.Timeout = 3 * time.Second
		pinger.SetPrivileged(privileged)
		if err := pinger.RunWithContext(ctx); err != nil {
			continue // Not allowed in this mode.
		}
		stats := pinger.Statistics()
		return PingResult{Up: stats.PacketsRecv > 0, Measured: true, Loss: lossOf(pingCount, stats.PacketsRecv), Avg: stats.AvgRtt, Min: stats.MinRtt, Max: stats.MaxRtt, Jitter: stats.StdDevRtt}
	}
	up, rtt := probeTCP(ctx, host)
	return PingResult{Up: up, Avg: rtt, Min: rtt, Max: rtt}
}

func lossOf(sent, received int) float64 {
	return float64(sent-min(received, sent)) / float64(sent) * 100
}
