package device

import (
	"regexp"
	"strings"
)

var (
	junosVersion    = regexp.MustCompile(`JUNOS ([^\s,\]]+)`)
	routerOSVersion = regexp.MustCompile(`RouterOS .*?(\d+\.\d+[\w.]*)\s*$`)
	wordVersion     = regexp.MustCompile(`(?i)\bversion[ :]+v?(\d[^\s,;]*)`)
	linuxKernel     = regexp.MustCompile(`^Linux \S+ (\d+\.\d+)`)
	iloVersion      = regexp.MustCompile(`^Integrated Lights-Out (\d+) (\d[\w.]*)`)
	dellVersion     = regexp.MustCompile(`, (\d+\.\d+[\d.]*)`)
	anyVersion      = regexp.MustCompile(`\bv?(\d+\.\d+(?:\.\d+)*[\w\-]*)`)
)

// Software reads the operating system and its version out of a device's own description. Devices
// word this every way there is, so an unknown wording gives the first thing that looks like a
// version, or nothing.
func Software(descr string) (os, version string) {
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
	case strings.Contains(descr, "Firepower Threat Defense") || strings.Contains(descr, "Secure Firewall Threat Defense"):
		return "Cisco Firepower Threat Defense", first(wordVersion)
	case strings.Contains(descr, "Adaptive Security Appliance"):
		return "Cisco ASA", first(wordVersion)
	case strings.HasPrefix(descr, "Integrated Lights-Out"):
		if m := iloVersion.FindStringSubmatch(descr); m != nil {
			return "HPE iLO " + m[1], m[2]
		}
		return "HPE iLO", ""
	case strings.HasPrefix(descr, "Dell Networking"), strings.HasPrefix(descr, "Dell EMC Networking"):
		return "Dell Networking OS", first(dellVersion)
	case strings.Contains(descr, "SmartFabric OS10"):
		return "Dell SmartFabric OS10", first(anyVersion)
	case strings.HasPrefix(descr, "ReadyNAS OS"):
		return "ReadyNAS OS", first(anyVersion)
	case strings.Contains(descr, "Fabric OS"):
		return "Fabric OS", first(anyVersion)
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

var partNumber = regexp.MustCompile(`^\d{2,3}-\d{5,}`)

// Hardware picks the model out of what a device's chassis says about itself. Makers fill these
// fields differently: some give the model, some a part number, some only a description.
func Hardware(vendor, name string, attrs map[string]string) string {
	model, descr := strings.TrimSpace(attrs["model"]), strings.TrimSpace(attrs["description"])
	// MikroTik: "RouterOS 7.25.1 on CCR2116-12G-4S+".
	if _, board, ok := strings.Cut(descr, " on "); ok && strings.HasPrefix(descr, "RouterOS") {
		return strings.TrimSpace(board)
	}
	if model != "" && !partNumber.MatchString(model) {
		return model
	}
	for _, text := range []string{descr, strings.TrimSpace(name)} {
		if text == "" || strings.EqualFold(text, "chassis") {
			continue
		}
		// The maker is shown beside it already.
		for _, prefix := range []string{vendor, "Juniper", "Cisco", "Dell", "HPE", "HP"} {
			if prefix != "" && len(text) > len(prefix)+1 && strings.EqualFold(text[:len(prefix)+1], prefix+" ") {
				text = text[len(prefix)+1:]
				break
			}
		}
		if len(text) > 60 {
			text = text[:60]
		}
		return text
	}
	return ""
}
