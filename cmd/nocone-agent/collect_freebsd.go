package main

import (
	"strconv"
	"strings"
)

func memory() []item {
	out, err := run("sysctl", "-n", "hw.physmem", "vm.stats.vm.v_page_size", "vm.stats.vm.v_free_count", "vm.stats.vm.v_inactive_count", "vm.stats.vm.v_cache_count")
	if err != nil {
		return nil
	}
	return parseFreeBSDMemory(string(out))
}

func load() []item {
	out, err := run("sysctl", "-n", "vm.loadavg")
	if err != nil {
		return nil
	}
	// The form is { 0.10 0.20 0.30 }.
	fields := strings.Fields(strings.Trim(strings.TrimSpace(string(out)), "{} "))
	var items []item
	for i, name := range []string{"1 minute", "5 minutes", "15 minutes"} {
		if i < len(fields) {
			if v, err := strconv.ParseFloat(fields[i], 64); err == nil {
				items = append(items, item{Kind: "load", Key: "load:" + name, Name: "Load, " + name + ", from the agent", Value: &v})
			}
		}
	}
	return items
}

func disks() []item {
	out, err := run("df", "-k", "-t", "ufs,zfs")
	if err != nil {
		return nil
	}
	return parseDF(string(out))
}

func services() []item { return nil }

func packages() []item {
	out, err := run("pkg", "info", "-q")
	if err != nil {
		return nil
	}
	return packageCount(strings.Count(string(out), "\n"), "pkg")
}
