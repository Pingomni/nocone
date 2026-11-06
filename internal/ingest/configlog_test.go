package ingest

import "testing"

func TestConfigChangeBy(t *testing.T) {
	for line, want := range map[string]string{
		"%SYS-5-CONFIG_I: Configured from console by jsmith on vty0 (10.0.0.5)":            "jsmith",
		"mgd[4411]: UI_COMMIT: User 'netops' requested 'commit' operation (comment: none)": "netops",
		"mgd[4411]: UI_COMMIT_COMPLETED: commit complete":                                  "",
		"system,info ip address changed by admin":                                          "admin",
		"system,info firewall filter rule added by alice":                                  "alice",
		"Configuration changed by user operator from 10.1.1.1":                             "operator",
		"%SHELL-5-CONFIG: running-config was changed by bob":                               "bob",
		"%LINK-3-UPDOWN: Interface Gi0/1, changed state to down":                           "",
		"sshd[1]: Accepted password for root from 10.0.0.5 port 22 ssh2":                   "",
		"dhcp lease 10.0.0.9 assigned to aa:bb:cc:dd:ee:ff":                                "",
	} {
		got, ok := ConfigChangeBy(line)
		if (want == "") == ok || got != want {
			t.Errorf("%q: %q %v", line, got, ok)
		}
	}
}
