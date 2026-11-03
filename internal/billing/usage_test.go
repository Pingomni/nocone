package billing

import (
	"testing"
	"time"
)

func TestPercentile95IsNearestRank(t *testing.T) {
	values := make([]float64, 100)
	for i := range values {
		values[i] = float64(i + 1) // 1 to 100, so the 95th of 100 is 95
	}
	if got := percentile95(values); got != 95 {
		t.Errorf("got %v", got)
	}
	if got := percentile95([]float64{5}); got != 5 {
		t.Errorf("one value: %v", got)
	}
	if got := percentile95(nil); got != 0 {
		t.Errorf("no values: %v", got)
	}
	if got := percentile95([]float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21}); got != 20 {
		t.Errorf("21 values: rank 20 of 21: %v", got)
	}
	if values[0] != 1 {
		t.Error("the input was changed")
	}
}

func TestTheWorstFivePercentIsNotBilled(t *testing.T) {
	samples := make([]Sample, 100)
	mbps := func(n float64) float64 { return n * 1e6 / 8 * SampleSeconds }
	for i := range samples {
		samples[i] = Sample{InBytes: mbps(10), OutBytes: mbps(4)}
	}
	for i := range 5 { // a burst of 5%, which is exactly what the 95th percentile forgives
		samples[i].InBytes = mbps(1000)
	}
	u := Measure(samples, "max")
	if u.Rate95 != 10e6 || u.In95Bps != 10e6 || u.Out95Bps != 4e6 {
		t.Errorf("max: %+v", u)
	}
	if got := Measure(samples, "sum").Rate95; got != 14e6 {
		t.Errorf("sum: %v", got)
	}
	samples[5].InBytes = mbps(1000) // one more sample over, and the burst now counts
	if got := Measure(samples, "max").Rate95; got != 1000e6 {
		t.Errorf("past 5%%: %v", got)
	}
	if u.InBytes != 95*mbps(10)+5*mbps(1000) {
		t.Errorf("total counts everything: %v", u.InBytes)
	}
}

func TestOverage(t *testing.T) {
	u := Usage{Rate95: 150e6, InBytes: 700, OutBytes: 400}
	if bps, bytes := Over(Terms{Kind: "cdr", CommitBps: 100e6}, u); bps != 50e6 || bytes != 0 {
		t.Errorf("cdr: %v %v", bps, bytes)
	}
	if bps, _ := Over(Terms{Kind: "cdr", CommitBps: 200e6}, u); bps != 0 {
		t.Errorf("under commit: %v", bps)
	}
	if bps, bytes := Over(Terms{Kind: "quota", QuotaBytes: 1000}, u); bps != 0 || bytes != 100 {
		t.Errorf("quota: %v %v", bps, bytes)
	}
	if _, bytes := Over(Terms{Kind: "quota", QuotaBytes: 2000}, u); bytes != 0 {
		t.Errorf("under quota: %v", bytes)
	}
	if got := UsedPercent(Terms{Kind: "cdr", CommitBps: 100e6}, u); got != 150 {
		t.Errorf("cdr percent: %v", got)
	}
	if got := UsedPercent(Terms{Kind: "quota", QuotaBytes: 2200}, u); got != 50 {
		t.Errorf("quota percent: %v", got)
	}
	if got := UsedPercent(Terms{Kind: "cdr"}, u); got != 0 {
		t.Errorf("no commit: %v", got)
	}
}

func TestPeriods(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		day             int
		now, start, end string
	}{
		{1, "2026-11-03 10:00", "2026-11-01 00:00", "2026-12-01 00:00"},
		{1, "2026-11-01 00:00", "2026-11-01 00:00", "2026-12-01 00:00"},
		{15, "2026-11-03 10:00", "2026-10-15 00:00", "2026-11-15 00:00"},
		{15, "2026-11-15 00:00", "2026-11-15 00:00", "2026-12-15 00:00"},
		{1, "2026-12-31 23:59", "2026-12-01 00:00", "2027-01-01 00:00"},
		{15, "2027-01-03 00:00", "2026-12-15 00:00", "2027-01-15 00:00"},
		{31, "2027-02-10 00:00", "2027-01-31 00:00", "2027-02-28 00:00"},
		{31, "2027-02-28 00:00", "2027-02-28 00:00", "2027-03-31 00:00"},
		{31, "2028-02-29 12:00", "2028-02-29 00:00", "2028-03-31 00:00"},
		{30, "2027-03-01 00:00", "2027-02-28 00:00", "2027-03-30 00:00"},
	}
	for _, c := range cases {
		start, end := Period(c.day, at(c.now))
		if !start.Equal(at(c.start)) || !end.Equal(at(c.end)) {
			t.Errorf("day %d at %s: %s to %s", c.day, c.now, start, end)
		}
	}
	// Periods meet exactly, with no gap or overlap, across every month.
	for _, day := range []int{1, 15, 28, 29, 30, 31} {
		_, end := Period(day, at("2026-01-15 00:00"))
		for range 30 {
			start, next := Period(day, end)
			if !start.Equal(end) {
				t.Fatalf("day %d: gap at %s, next starts %s", day, end, start)
			}
			end = next
		}
	}
}

func TestExpectedSamples(t *testing.T) {
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got := Expected(start, end, start.Add(-time.Hour)); got != 30*288 {
		t.Errorf("a whole month: %d", got)
	}
	if got := Expected(start, end, end.Add(-time.Hour-time.Minute)); got != 13 {
		t.Errorf("began near the end: %d", got)
	}
	if got := Expected(start, end, end.Add(time.Hour)); got != 0 {
		t.Errorf("began after: %d", got)
	}
}
