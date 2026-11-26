// Package capture records a device's SNMP data as a file that can be replayed in tests,
// with what identifies the owner removed.
package capture

import (
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/gosnmp/gosnmp"

	"github.com/Pingomni/nocone/internal/snmp"
)

// Roots are the subtrees recorded by default: all standard and vendor data.
var Roots = []string{"1.3.6.1.2.1", "1.3.6.1.4.1", "1.0.8802.1.1.2"}

// Walker reads a subtree.
type Walker interface {
	Walk(oid string) ([]snmp.Var, error)
}

var (
	ipPattern = regexp.MustCompile(`\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b`)
	// emailPattern catches contact details anywhere, such as in descriptions.
	emailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+`)
)

// These scalars identify the owner, so their values are replaced outright.
var redacted = map[string]string{
	"1.3.6.1.2.1.1.4.0": "noc@example.net",
	"1.3.6.1.2.1.1.5.0": "captured-device",
	"1.3.6.1.2.1.1.6.0": "Redacted location",
}

// Column values that describe a network's own layout, replaced whatever their type.
var redactedTables = []string{
	"1.3.6.1.2.1.31.1.1.1.18",  // ifAlias
	"1.0.8802.1.1.2.1.4.1.1.9", // lldpRemSysName
	"1.0.8802.1.1.2.1.4.1.1.10",
	"1.3.6.1.4.1.9.9.23.1.2.1.1.6", // cdpCacheDeviceId
	"1.3.6.1.2.1.47.1.1.1.1.11",    // entPhysicalSerialNum
}

// Tables indexed by an IPv4 address, whose address sits in the OID itself.
var ipIndexed = []string{"1.3.6.1.2.1.4.20.1.", "1.3.6.1.2.1.15.3.1.", "1.3.6.1.2.1.14.10.1.", "1.3.6.1.2.1.4.22.1."}

// Sanitizer maps real addresses to documentation ones, consistently, so relationships survive.
type Sanitizer struct {
	addresses map[string]string
}

// NewSanitizer creates a Sanitizer.
func NewSanitizer() *Sanitizer { return &Sanitizer{addresses: map[string]string{}} }

func (s *Sanitizer) address(real string) string {
	if real == "0.0.0.0" || strings.HasPrefix(real, "255.") || real == "127.0.0.1" {
		return real
	}
	mapped, ok := s.addresses[real]
	if !ok {
		n := len(s.addresses) + 1
		mapped = fmt.Sprintf("198.18.%d.%d", n/254, n%254+1) // RFC 2544 benchmarking range
		s.addresses[real] = mapped
	}
	return mapped
}

func (s *Sanitizer) oid(oid string) string {
	for _, table := range ipIndexed {
		if !strings.HasPrefix(oid, table) {
			continue
		}
		parts := strings.Split(oid, ".")
		if len(parts) < 4 {
			return oid
		}
		tail := parts[len(parts)-4:]
		mapped := s.address(strings.Join(tail, "."))
		return strings.Join(append(parts[:len(parts)-4:len(parts)-4], strings.Split(mapped, ".")...), ".")
	}
	return oid
}

func (s *Sanitizer) text(text string) string {
	text = ipPattern.ReplaceAllStringFunc(text, s.address)
	return emailPattern.ReplaceAllString(text, "noc@example.net")
}

// Line turns one value into an snmprec line, with identifying details removed.
func (s *Sanitizer) Line(v snmp.Var) (string, bool) {
	oid := s.oid(strings.TrimPrefix(v.OID, "."))
	if replacement, ok := redacted[oid]; ok {
		return oid + "|4|" + replacement, true
	}
	for _, table := range redactedTables {
		if strings.HasPrefix(oid, table+".") {
			return oid + "|4|redacted", true
		}
	}
	tag := int(v.Type)
	switch v.Type {
	case gosnmp.OctetString:
		raw, _ := v.Value.([]byte)
		for _, b := range raw {
			if b < 0x20 || b > 0x7e {
				return oid + "|4x|" + hex.EncodeToString(raw), true
			}
		}
		return oid + "|4|" + s.text(string(raw)), true
	case gosnmp.IPAddress:
		text, _ := v.Value.(string)
		return oid + "|64|" + s.address(text), true
	case gosnmp.ObjectIdentifier:
		text, _ := v.Value.(string)
		return oid + "|6|" + strings.TrimPrefix(text, "."), true
	case gosnmp.Integer:
		n, _ := v.Value.(int)
		return oid + "|2|" + strconv.Itoa(n), true
	case gosnmp.Counter32, gosnmp.Gauge32, gosnmp.TimeTicks, gosnmp.Counter64:
		return oid + "|" + strconv.Itoa(tag) + "|" + strconv.FormatUint(v.Uint64(), 10), true
	}
	return "", false
}

// SupportRoots are the subtrees recorded from the app for a device that isn't fully supported:
// what identifies the model, the standard tables profiles read, and everything the vendor adds.
// Routing and forwarding tables are left out. They can hold a million rows and say nothing about
// the model.
var SupportRoots = []string{
	"1.3.6.1.2.1.1", "1.3.6.1.2.1.2", "1.3.6.1.2.1.4.20", "1.3.6.1.2.1.10", "1.3.6.1.2.1.15.3", "1.3.6.1.2.1.17.1", "1.3.6.1.2.1.17.2",
	"1.3.6.1.2.1.25", "1.3.6.1.2.1.26", "1.3.6.1.2.1.31", "1.3.6.1.2.1.33", "1.3.6.1.2.1.43", "1.3.6.1.2.1.47", "1.3.6.1.2.1.99", "1.3.6.1.2.1.105",
	"1.0.8802.1.1.2", "1.3.6.1.4.1",
}

// Record walks every root and writes a sanitised recording. It returns how many values were written.
func Record(w Walker, roots []string, out io.Writer) (int, error) {
	n, failed, err := record(w, roots, out, 0)
	if err == nil && len(failed) > 0 {
		return 0, fmt.Errorf("walk %s", failed[0])
	}
	return n, err
}

// RecordPartial is Record for a device that may not answer everything: a subtree that fails or runs
// out of time is left out and named in failed, and the rest is still written. It stops reading once
// limit values are held.
func RecordPartial(w Walker, roots []string, out io.Writer, limit int) (n int, failed []string, err error) {
	return record(w, roots, out, limit)
}

func record(w Walker, roots []string, out io.Writer, limit int) (int, []string, error) {
	if _, err := fmt.Fprintln(out, "# Captured by nocone capture. Identifying details are replaced, but review before sharing."); err != nil {
		return 0, nil, err
	}
	sanitizer := NewSanitizer()
	var lines, failed []string
	for _, root := range roots {
		if limit > 0 && len(lines) >= limit {
			failed = append(failed, root+": left out, the recording was already full")
			continue
		}
		vars, err := w.Walk(root)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", root, err))
			continue
		}
		for _, v := range vars {
			if line, ok := sanitizer.Line(v); ok {
				lines = append(lines, line)
			}
		}
	}
	sort.Strings(lines)
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return 0, nil, err
		}
	}
	return len(lines), failed, nil
}
