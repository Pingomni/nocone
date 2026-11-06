package alert

import "testing"

func TestSubjectNamesWhoIsAffected(t *testing.T) {
	m := Message{Event: "firing", Severity: "critical", Text: "sw1 is not responding"}
	if got := m.subject(); got != "Critical: sw1 is not responding" {
		t.Errorf("no one affected: %q", got)
	}
	m.Affected = []string{"Acme", "Bravo"}
	if got := m.subject(); got != "Critical: sw1 is not responding (affects Acme, Bravo)" {
		t.Errorf("two affected: %q", got)
	}
	m.Event, m.Affected = "resolved", []string{"A", "B", "C", "D", "E"}
	if got := m.subject(); got != "Resolved: sw1 is not responding (affects A, B, C and 2 more)" {
		t.Errorf("five affected: %q", got)
	}
	if err := CheckTemplate(`{{.Text}} for {{join .Affected ", "}}`); err != nil {
		t.Errorf("join in a template: %v", err)
	}
}
