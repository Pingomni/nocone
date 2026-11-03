// Package billing keeps traffic bills: what a customer's ports moved, measured against a committed
// rate at the 95th percentile or against a transfer quota, month by month.
package billing

import (
	"math"
	"sort"
	"time"
)

// SampleSeconds is how long each sample covers.
const SampleSeconds = 300

// Sample is what a bill's ports moved in the five minutes ending at At.
type Sample struct {
	At       time.Time
	InBytes  float64
	OutBytes float64
}

// Usage is what a bill's ports did in a period.
type Usage struct {
	In95Bps  float64 `json:"in_95_bps"`
	Out95Bps float64 `json:"out_95_bps"`
	Rate95   float64 `json:"rate_95_bps"`
	InBytes  float64 `json:"in_bytes"`
	OutBytes float64 `json:"out_bytes"`
	Samples  int     `json:"samples"`
}

// Terms are what a bill's usage is measured against.
type Terms struct {
	Kind       string `json:"kind"`  // cdr or quota
	Basis      string `json:"basis"` // for cdr: max is the higher of in and out, sum is both added
	CommitBps  int64  `json:"commit_bps"`
	QuotaBytes int64  `json:"quota_bytes"`
}

// percentile95 is the nearest-rank value: with 100 samples, the 95th smallest. The worst 5% of
// samples don't count, which is about 36 hours of a 30-day month.
func percentile95(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	rank := int(math.Ceil(float64(len(sorted)) * 0.95))
	return sorted[max(rank-1, 0)]
}

func bytesToBps(b float64) float64 { return b * 8 / SampleSeconds }

// Measure works out a period's usage from its samples.
func Measure(samples []Sample, basis string) Usage {
	u := Usage{Samples: len(samples)}
	in := make([]float64, len(samples))
	out := make([]float64, len(samples))
	both := make([]float64, len(samples))
	for i, s := range samples {
		in[i], out[i], both[i] = bytesToBps(s.InBytes), bytesToBps(s.OutBytes), bytesToBps(s.InBytes+s.OutBytes)
		u.InBytes += s.InBytes
		u.OutBytes += s.OutBytes
	}
	u.In95Bps, u.Out95Bps = percentile95(in), percentile95(out)
	if basis == "sum" {
		u.Rate95 = percentile95(both)
	} else {
		u.Rate95 = max(u.In95Bps, u.Out95Bps)
	}
	return u
}

// Over says how far usage went past the terms: bits per second for a committed rate, and bytes for
// a quota. The other is zero.
func Over(t Terms, u Usage) (bps, bytes float64) {
	if t.Kind == "quota" {
		return 0, max(0, u.InBytes+u.OutBytes-float64(t.QuotaBytes))
	}
	return max(0, u.Rate95-float64(t.CommitBps)), 0
}

// UsedPercent says how much of what's allowed has been used.
func UsedPercent(t Terms, u Usage) float64 {
	if t.Kind == "quota" {
		if t.QuotaBytes <= 0 {
			return 0
		}
		return (u.InBytes + u.OutBytes) / float64(t.QuotaBytes) * 100
	}
	if t.CommitBps <= 0 {
		return 0
	}
	return u.Rate95 / float64(t.CommitBps) * 100
}

func monthStart(year int, month time.Month, day int) time.Time {
	last := time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(year, month, min(day, last), 0, 0, 0, 0, time.UTC)
}

// Period gives the billing period holding a moment, in UTC. A billing day of 31 falls on the last day
// of a shorter month, and returns to the 31st the month after.
func Period(day int, at time.Time) (start, end time.Time) {
	at = at.UTC()
	start = monthStart(at.Year(), at.Month(), day)
	if at.Before(start) {
		start = monthStart(at.Year(), at.Month()-1, day)
		return start, monthStart(at.Year(), at.Month(), day)
	}
	return start, monthStart(at.Year(), at.Month()+1, day)
}

// Expected says how many samples a whole period holds, from when the bill began if that's later.
func Expected(start, end, created time.Time) int {
	if created.After(start) {
		start = created.Truncate(SampleSeconds * time.Second)
	}
	if !end.After(start) {
		return 0
	}
	return int(end.Sub(start) / (SampleSeconds * time.Second))
}
