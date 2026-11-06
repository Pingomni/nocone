package trace

import (
	"fmt"
	"slices"
	"strings"
)

const (
	minSamples = 10
	// A hop this much slower than the one before it, and everything after it too, is where delay starts.
	delayJump = 30.0
)

// HopStat is one hop over some span of time.
type HopStat struct {
	Hop   int      `json:"hop"`
	IP    string   `json:"ip"`
	Name  string   `json:"name"`
	Sent  int      `json:"sent"`
	Lost  int      `json:"lost"`
	Loss  float64  `json:"loss"`
	Last  *float64 `json:"last_ms"`
	Avg   *float64 `json:"avg_ms"`
	Min   *float64 `json:"min_ms"`
	Max   *float64 `json:"max_ms"`
	Final bool     `json:"final"`
}

// Diagnosis says what a path's numbers mean.
type Diagnosis struct {
	State   string `json:"state"`
	Summary string `json:"summary"`
	// Hop is where the trouble starts, or 0.
	Hop int `json:"hop"`
	// Ignored lists hops showing loss that doesn't matter, because later hops don't lose anything.
	Ignored []int `json:"ignored"`
}

func hopLabel(h HopStat) string {
	switch {
	case h.Name != "" && h.IP != "":
		return fmt.Sprintf("hop %d (%s, %s)", h.Hop, h.Name, h.IP)
	case h.IP != "":
		return fmt.Sprintf("hop %d (%s)", h.Hop, h.IP)
	}
	return fmt.Sprintf("hop %d", h.Hop)
}

func answering(hops []HopStat) []HopStat {
	out := []HopStat{}
	for _, h := range hops {
		if h.IP != "" && h.Sent > 0 {
			out = append(out, h)
		}
	}
	return out
}

// Diagnose works out where a problem starts. What counts is the end of the path: a router on the way
// can be too busy to answer a probe and still forward traffic perfectly, so loss only matters if it
// carries on to the destination.
func Diagnose(hops []HopStat, reached bool, lossWarn, latencyWarn float64) Diagnosis {
	d := Diagnosis{State: "ok", Ignored: []int{}}
	seen := answering(hops)
	if len(hops) == 0 {
		return Diagnosis{State: "waiting", Summary: "Waiting for the first trace.", Ignored: []int{}}
	}
	last := hops[len(hops)-1]
	if cycle := RoutingLoop(hops); !reached && len(cycle) > 0 {
		names := make([]string, len(cycle))
		for i, h := range cycle {
			names[i] = hopLabel(h)
		}
		d.State, d.Hop = "loop", cycle[0].Hop
		d.Summary = fmt.Sprintf("Routing loop: packets go round between %s and never reach the destination. Each router sends this destination back to the other, so check their routes to it, often a static or default route pointing the wrong way.", strings.Join(names, " and "))
		return d
	}
	if !reached {
		d.State = "unreachable"
		if len(seen) == 0 {
			d.Summary = "Nothing answers along this path, not even the first hop. Check this server's connection, and that the network allows these probes."
			return d
		}
		end := seen[len(seen)-1]
		d.Hop = end.Hop
		d.Summary = fmt.Sprintf("The destination isn't answering. The last answer came from %s, so the path stops after it, or the destination ignores this kind of probe.", hopLabel(end))
		return d
	}
	if last.Sent < minSamples {
		d.State = "waiting"
		d.Summary = fmt.Sprintf("Collecting samples: %d of %d so far.", last.Sent, minSamples)
		return d
	}
	if lossWarn <= 0 {
		lossWarn = 1
	}
	// Loss on the way that doesn't reach the end is only routers ignoring probes.
	for _, h := range seen[:max(len(seen)-1, 0)] {
		if h.Loss >= lossWarn && last.Loss < h.Loss/2 {
			d.Ignored = append(d.Ignored, h.Hop)
		}
	}
	if last.Loss >= lossWarn {
		d.State = "loss"
		start := last
		// Walk back from the end while hops keep losing at least half as much.
		for i := len(seen) - 1; i >= 0; i-- {
			if seen[i].Loss < last.Loss/2 {
				break
			}
			start = seen[i]
		}
		d.Hop = start.Hop
		switch {
		case start.Hop == last.Hop:
			d.Summary = fmt.Sprintf("%.1f%% of packets are lost, only at the destination. The path to it is clean, so look at the destination itself or its last link.", last.Loss)
		case start.Hop == 1:
			d.Summary = fmt.Sprintf("%.1f%% of packets are lost, starting at the first hop, %s, and on to the destination. The problem is close to this server.", last.Loss, hopLabel(start))
		default:
			d.Summary = fmt.Sprintf("%.1f%% of packets are lost, starting at %s and on to the destination. Look at that hop and the link before it.", last.Loss, hopLabel(start))
		}
		return d
	}
	if latencyWarn > 0 && last.Avg != nil && *last.Avg >= latencyWarn {
		d.State = "latency"
		d.Hop = last.Hop
		// Where most of the delay is added, and stays.
		previous := 0.0
		for _, h := range seen {
			if h.Avg == nil {
				continue
			}
			if *h.Avg-previous >= delayJump && *h.Avg-*last.Avg <= delayJump && d.Hop == last.Hop {
				d.Hop = h.Hop
			}
			previous = *h.Avg
		}
		for _, h := range seen {
			if h.Hop == d.Hop {
				d.Summary = fmt.Sprintf("Latency to the destination averages %.0f ms, past the %.0f ms limit. Most of it is added at %s.", *last.Avg, latencyWarn, hopLabel(h))
			}
		}
		return d
	}
	if last.Avg != nil {
		d.Summary = fmt.Sprintf("The path is healthy: %.1f%% loss and %.0f ms on average to the destination.", last.Loss, *last.Avg)
	} else {
		d.Summary = "The path is healthy."
	}
	if len(d.Ignored) > 0 {
		list := []string{}
		for _, h := range d.Ignored {
			list = append(list, fmt.Sprint(h))
		}
		d.Summary += fmt.Sprintf(" Loss at %s %s can be ignored, because later hops don't lose anything: those routers just give probes low priority.", plural(len(list), "hop", "hops"), strings.Join(list, ", "))
	}
	return d
}

// RoutingLoop finds routers that a path goes round and round, as a trace shows a routing loop: the
// same addresses repeat in the same order, A B A B, until the probes run out of hops. It returns one
// turn of the loop, or nothing. An address answering twice in a row isn't a loop, as some routers do
// that, so a turn must take at least two hops and be seen in full twice.
func RoutingLoop(hops []HopStat) []HopStat {
	for i := range hops {
		if hops[i].IP == "" {
			continue
		}
		for j := i + 2; j < len(hops); j++ {
			if hops[j].IP != hops[i].IP {
				continue
			}
			turn := j - i
			same := 0
			for k := i; k+turn < len(hops) && hops[k].IP != "" && hops[k].IP == hops[k+turn].IP; k++ {
				same++
			}
			if same < turn {
				continue
			}
			distinct := map[string]bool{}
			for _, h := range hops[i:j] {
				distinct[h.IP] = true
			}
			if len(distinct) >= 2 {
				return slices.Clone(hops[i:j])
			}
		}
	}
	return nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
