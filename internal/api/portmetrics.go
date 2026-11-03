package api

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/Pingomni/nocone/internal/metrics"
)

// ethernetLabels are the names of the Ethernet error counters.
var ethernetLabels = map[string]string{
	"alignment": "Alignment", "fcs": "FCS", "single_collision": "Single collision", "multiple_collision": "Multiple collision",
	"sqe": "SQE test", "deferred": "Deferred", "late_collision": "Late collision", "excessive_collision": "Excessive collision",
	"mac_transmit": "MAC transmit", "carrier": "Carrier sense", "too_long": "Frame too long", "mac_receive": "MAC receive", "symbol": "Symbol",
}

// maxEthernetLines keeps the graph readable. These are the error types that happened most.
const maxEthernetLines = 5

// writePortMetric answers for a port's finer graphs. Selector holds only IDs already validated.
func (s *Server) writePortMetric(w http.ResponseWriter, r *http.Request, kind, deviceID, portID, selector string, start, end time.Time, step, rate time.Duration) {
	seconds := int(rate.Seconds())
	series := func(name, metric, scale string) metrics.NamedQuery {
		return metrics.NamedQuery{Name: name, Query: fmt.Sprintf(`sum(rate(%s{%s}[%ds]))%s`, metric, selector, seconds, scale)}
	}
	switch kind {
	case "unicast":
		s.writeRange(w, r, []metrics.NamedQuery{series("In", "nocone_port_in_ucast_total", ""), series("Out", "nocone_port_out_ucast_total", "")}, start, end, step)
	case "nonunicast":
		s.writeRange(w, r, []metrics.NamedQuery{
			series("Multicast in", "nocone_port_in_mcast_total", ""), series("Multicast out", "nocone_port_out_mcast_total", ""),
			series("Broadcast in", "nocone_port_in_bcast_total", ""), series("Broadcast out", "nocone_port_out_bcast_total", ""),
		}, start, end, step)
	case "discards":
		s.writeRange(w, r, []metrics.NamedQuery{series("In", "nocone_port_in_discards_total", ""), series("Out", "nocone_port_out_discards_total", "")}, start, end, step)
	case "ipv6":
		s.writeRange(w, r, []metrics.NamedQuery{series("In", "nocone_port_in_ipv6_octets_total", " * 8"), series("Out", "nocone_port_out_ipv6_octets_total", " * 8")}, start, end, step)
	case "pktsize":
		size := func(name, direction string) metrics.NamedQuery {
			return metrics.NamedQuery{Name: name, Query: fmt.Sprintf(`sum(rate(nocone_port_%s_octets_total{%s}[%ds])) / sum(rate(nocone_port_%s_packets_total{%s}[%ds]))`, direction, selector, seconds, direction, selector, seconds)}
		}
		s.writeRange(w, r, []metrics.NamedQuery{size("In", "in"), size("Out", "out")}, start, end, step)
	case "percent":
		ports, err := s.devices.Ports(r.Context(), userFrom(r.Context()).TenantID, deviceID)
		if err != nil {
			s.fail(w, "list ports", err)
			return
		}
		var speed int64
		for _, p := range ports {
			if p.ID == portID {
				speed = p.SpeedBps
			}
		}
		if speed <= 0 {
			writeJSON(w, http.StatusOK, metrics.RangeResult{Times: []int64{}, Series: []metrics.Series{}})
			return
		}
		scale := fmt.Sprintf(" * 800 / %d", speed)
		s.writeRange(w, r, []metrics.NamedQuery{series("In", "nocone_port_in_octets_total", scale), series("Out", "nocone_port_out_octets_total", scale)}, start, end, step)
	case "fdb":
		window := int(max(rate, 11*time.Minute).Seconds())
		s.writeRange(w, r, []metrics.NamedQuery{{Name: "MAC addresses", Query: fmt.Sprintf(`last_over_time(nocone_port_fdb_entries{%s}[%ds])`, selector, window)}}, start, end, step)
	case "ethernet":
		// Read every few minutes, so the window must span more than one reading.
		window := int(max(rate, 11*time.Minute).Seconds())
		times, grouped, err := s.metrics.QueryGrouped(r.Context(), fmt.Sprintf(`sum by (kind) (rate(nocone_port_ethernet_errors_total{%s}[%ds]))`, selector, window), "kind", start, end, step)
		if err != nil {
			s.fail(w, "read Ethernet errors", err)
			return
		}
		writeJSON(w, http.StatusOK, ethernetSeries(times, grouped))
	default:
		writeError(w, http.StatusBadRequest, "Unknown metric.")
	}
}

// ethernetSeries keeps the error types that actually happened, worst first. A counter that has moved
// once but isn't moving now adds nothing to a graph of problems.
func ethernetSeries(times []int64, grouped map[string][]*float64) metrics.RangeResult {
	type ranked struct {
		kind  string
		total float64
	}
	var list []ranked
	for kind, values := range grouped {
		total := 0.0
		for _, v := range values {
			if v != nil {
				total += *v
			}
		}
		if total > 0 {
			list = append(list, ranked{kind, total})
		}
	}
	sort.Slice(list, func(a, b int) bool {
		if list[a].total != list[b].total {
			return list[a].total > list[b].total
		}
		return list[a].kind < list[b].kind
	})
	if len(list) > maxEthernetLines {
		list = list[:maxEthernetLines]
	}
	out := metrics.RangeResult{Times: times, Series: []metrics.Series{}}
	for _, r := range list {
		name := ethernetLabels[r.kind]
		if name == "" {
			name = r.kind
		}
		out.Series = append(out.Series, metrics.Series{Name: name, Values: grouped[r.kind]})
	}
	return out
}
