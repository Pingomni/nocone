package ingest

import (
	"regexp"
	"strings"
)

// configChange recognises a device's own log line saying its configuration was changed, and who by.
// Each pattern's last group is the user.
var configChange = []*regexp.Regexp{
	regexp.MustCompile(`(?i)%sys-5-config_i: configured from .*? by ([\w.@\\-]+)`),
	regexp.MustCompile(`(?i)ui_commit(?:_completed)?:? .*?user '([^']+)'`),
	regexp.MustCompile(`(?i)\bcommit(?:ted)? (?:complete|completed|succeeded)? ?by (?:user )?['"]?([\w.@\\-]+)`),
	regexp.MustCompile(`(?i)\bconfig(?:uration)? (?:was )?(?:changed|modified|saved|updated) by (?:user )?['"]?([\w.@\\-]+)`),
	regexp.MustCompile(`(?i)running-config (?:was )?(?:changed|modified) by (?:user )?['"]?([\w.@\\-]+)`),
	// RouterOS: "ip address changed by admin", "firewall rule added by admin".
	regexp.MustCompile(`(?i)\b(?:added|changed|removed|moved|enabled|disabled) by ([\w.@\\-]+)\s*$`),
}

// ConfigChangeBy returns who a log line says changed the configuration, and whether it says so.
func ConfigChangeBy(text string) (string, bool) {
	for _, re := range configChange {
		if m := re.FindStringSubmatch(text); m != nil {
			user := strings.Trim(m[len(m)-1], `'".,;:()`)
			if user == "" {
				user = "unknown"
			}
			return user, true
		}
	}
	return "", false
}
