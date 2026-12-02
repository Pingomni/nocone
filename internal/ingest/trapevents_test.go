package ingest

import "testing"

func TestTrapEvents(t *testing.T) {
	for _, c := range []struct {
		oid            string
		vars           map[string]string
		severity, text string
	}{
		{smlRoot + ".0.0", map[string]string{smlTrapValues + ".2.0": "20", smlTrapValues + ".3.0": "2", smlTrapValues + ".6.0": "3"}, "warning", "Tape drive 2 alert: clean now"},
		{smlRoot + ".0.0", map[string]string{smlTrapValues + ".2": "3", smlTrapValues + ".6": "6"}, "critical", "Tape drive alert: hard error"},
		{smlRoot + ".0.1", map[string]string{smlTrapValues + ".4.0": "16", smlTrapValues + ".6.0": "5"}, "serious", "Library alert: door"},
		{smlRoot + ".0.1", map[string]string{smlTrapValues + ".4.0": "99"}, "warning", "Library alert: alert 99"},
		{ts4300Trap, map[string]string{ts4300Event + ".1.0": "2021", ts4300Event + ".2.0": "Drive 1 fan failed", ts4300Event + ".3.0": "1"}, "serious", "Library reports: Drive 1 fan failed (event 2021)"},
		{ts4300Trap, map[string]string{ts4300Event + ".2.0": "User logged in", ts4300Event + ".3.0": "4"}, "", ""},
		{"1.3.6.1.6.3.1.1.5.3", map[string]string{"1.3.6.1.2.1.2.2.1.1.5": "5"}, "", ""},
	} {
		if severity, text := trapEvent(c.oid, c.vars); severity != c.severity || text != c.text {
			t.Errorf("%s: got %q %q, want %q %q", c.oid, severity, text, c.severity, c.text)
		}
	}
}
