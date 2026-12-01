package poller

import (
	"context"
	"testing"
	"time"

	"github.com/Pingomni/nocone/internal/profile"
)

func ids(specs []profile.Spec) map[string]bool {
	out := map[string]bool{}
	for _, s := range specs {
		out[s.ID] = true
	}
	return out
}

// A slow device isn't asked every interval for readings it doesn't have; a fast one still is.
func TestSlowDeviceSparedEmptyReadings(t *testing.T) {
	c := NewCollector(time.Second, 1, nil)
	specs := []profile.Spec{{ID: "ports-extra", Interval: 60}, {ID: "ups", Interval: 60}}
	start := time.Now()

	for _, slow := range []bool{true, false} {
		dev := "fast"
		if slow {
			dev = "slow"
		}
		c.slow[dev] = slow
		if got := ids(c.dueSpecs(dev, specs, start)); !got["ups"] || !got["ports-extra"] {
			t.Fatalf("%s: first poll asks everything, got %v", dev, got)
		}
		c.noteEmpty(dev, "ups", true, start)
		c.noteEmpty(dev, "ports-extra", false, start)

		next := ids(c.dueSpecs(dev, specs, start.Add(61*time.Second)))
		if !next["ports-extra"] {
			t.Fatalf("%s: a reading with rows is asked every interval", dev)
		}
		if next["ups"] == slow {
			t.Fatalf("%s: empty reading asked=%v", dev, next["ups"])
		}
	}
	// After an hour the slow device is asked again, in case the table has appeared.
	if !ids(c.dueSpecs("slow", specs, start.Add(emptyRecheck+time.Minute)))["ups"] {
		t.Fatal("empty reading never asked again")
	}
	// Rows coming back ends the sparing.
	c.noteEmpty("slow", "ups", false, start)
	if _, ok := c.empty["slow"]["ups"]; ok {
		t.Fatal("reading with rows still marked empty")
	}
}

// Readings a poll had no time for are first in line next time, not a whole interval later.
func TestUnreachedReadingsDueNextPoll(t *testing.T) {
	c := NewCollector(time.Second, 1, nil)
	specs := []profile.Spec{{ID: "a", Interval: 300}, {ID: "b", Interval: 300}}
	now := time.Now()
	due := c.dueSpecs("dev", specs, now)
	c.unmark("dev", due[1:])
	got := ids(c.dueSpecs("dev", specs, now.Add(time.Minute)))
	if got["a"] || !got["b"] {
		t.Fatalf("next poll asks %v, want only b", got)
	}
}

func TestTimeLeftKeepsTimeToStore(t *testing.T) {
	if !timeLeft(context.Background()) {
		t.Fatal("no deadline means time is left")
	}
	soon, cancel := context.WithTimeout(context.Background(), storeReserve/2)
	defer cancel()
	if timeLeft(soon) {
		t.Fatal("must stop with less than the reserve left")
	}
	later, cancel2 := context.WithTimeout(context.Background(), storeReserve*3)
	defer cancel2()
	if !timeLeft(later) {
		t.Fatal("plenty of time should be left")
	}
}
