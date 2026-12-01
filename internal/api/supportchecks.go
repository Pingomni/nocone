package api

import (
	"context"
	"fmt"
	"time"

	"github.com/Pingomni/nocone/internal/faults"
	"github.com/Pingomni/nocone/internal/support"
	"github.com/Pingomni/nocone/internal/webtls"
)

// supportChecks is what this server can say about its own health for the support file: never an
// address, a name or a secret, only what's wrong and how often.
func (s *Server) supportChecks(ctx context.Context) []support.Problem {
	var out []support.Problem
	add := func(level, area, what, hint string, count int) {
		out = append(out, support.Problem{Level: level, Area: area, What: what, Hint: hint, Count: count})
	}

	if s.webTLS != nil {
		info := s.webTLS.Info()
		if c := info.Certificate; c != nil {
			days := int(time.Until(c.NotAfter).Hours() / 24)
			switch {
			case days < 0:
				add("critical", "https", "The HTTPS certificate has expired", "Replace it under Settings, System, HTTPS certificate.", 0)
			case days < 14 && info.Source != webtls.SourceLetsEncrypt:
				add("critical", "https", fmt.Sprintf("The HTTPS certificate expires in %d days", days), "", 0)
			case days < 10:
				add("warning", "https", fmt.Sprintf("Let's Encrypt hasn't renewed the certificate, %d days left", days), "", 0)
			}
			if c.SelfSigned {
				add("info", "https", "The HTTPS certificate is self-signed ("+info.Source+")", "Browsers warn about it.", 0)
			}
		}
		if info.Error != "" {
			add("warning", "https", faults.Mask(info.Error), "", 0)
		}
	}

	if s.syslogManager != nil {
		st := s.syslogManager.Status()
		for _, l := range []struct{ name, err string }{
			{"Syslog over UDP", st.UDP.Error}, {"Syslog over TCP", st.TCP.Error}, {"Syslog over TLS", st.TLS.Error},
			{"SNMP traps", st.Traps.Error}, {"NetFlow and IPFIX", st.Flows.Error},
		} {
			if l.err != "" {
				add("critical", "listeners", l.name+" can't listen: "+faults.Mask(l.err), "", 0)
			}
		}
		reasons := map[string]int64{}
		senders := map[string]int{}
		for _, r := range st.TrapsRefused {
			reasons[r.Reason] += r.Traps
			senders[r.Reason]++
		}
		for reason, n := range reasons {
			add("warning", "traps", fmt.Sprintf("Traps turned away (%s) from %d senders", reason, senders[reason]), "Settings, System lists the addresses.", int(n))
		}
		if len(st.Ignored) > 0 {
			add("info", "syslog", fmt.Sprintf("Syslog from %d addresses that aren't devices was ignored", len(st.Ignored)), "", 0)
		}
		if st.Dropped > 0 {
			add("warning", "syslog", "Log messages were dropped", "The log store couldn't keep up or wasn't reachable.", int(st.Dropped))
		}
	}

	if s.logStore != nil {
		ping, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := s.logStore.Ping(ping)
		cancel()
		if err != nil {
			add("critical", "storage", "The log store doesn't answer: "+faults.Mask(err.Error()), "", 0)
		}
	}
	if disk := s.lowDisk(ctx); disk != nil {
		add("critical", "storage", fmt.Sprintf("The metric store's disk is nearly full: %d MB free, recording stops at %d MB", disk.FreeBytes>>20, disk.LimitBytes>>20), "", 0)
	}
	return out
}
