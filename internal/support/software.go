package support

import (
	"regexp"
	"strings"
)

var (
	junosVersion    = regexp.MustCompile(`JUNOS ([^\s,\]]+)`)
	routerOSVersion = regexp.MustCompile(`RouterOS .*?(\d+\.\d+[\w.]*)\s*$`)
	wordVersion     = regexp.MustCompile(`(?i)\bversion[ :]+v?(\d[^\s,;]*)`)
	linuxKernel     = regexp.MustCompile(`^Linux \S+ (\d+\.\d+)`)
	anyVersion      = regexp.MustCompile(`\bv?(\d+\.\d+(?:\.\d+)*[\w\-]*)`)
)

// software reads the operating system and its version out of a device's own description. Devices
// word this every way there is, so an unknown wording gives the first thing that looks like a
// version, or nothing.
func software(descr string) (os, version string) {
	first := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(descr); m != nil {
			if !strings.Contains(m[1], "(") {
				return strings.TrimRight(m[1], ")")
			}
			return m[1]
		}
		return ""
	}
	switch {
	case strings.Contains(descr, "JUNOS"):
		return "Junos", first(junosVersion)
	case strings.HasPrefix(descr, "RouterOS"):
		return "RouterOS", first(routerOSVersion)
	case strings.Contains(descr, "IOS-XE") || strings.Contains(descr, "IOS XE") || strings.Contains(descr, "IOSD"):
		return "Cisco IOS XE", first(wordVersion)
	case strings.Contains(descr, "IOS XR"):
		return "Cisco IOS XR", first(wordVersion)
	case strings.Contains(descr, "NX-OS"):
		return "Cisco NX-OS", first(wordVersion)
	case strings.Contains(descr, "Cisco IOS"):
		return "Cisco IOS", first(wordVersion)
	case strings.HasPrefix(descr, "Linux "):
		// The kernel's major and minor only: the rest differs on every server.
		return "Linux", first(linuxKernel)
	case strings.Contains(descr, "Windows"):
		return "Windows", first(wordVersion)
	}
	if v := first(wordVersion); v != "" {
		return "", v
	}
	return "", first(anyVersion)
}
