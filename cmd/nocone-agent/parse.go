package main

import (
	"sort"
	"strconv"
	"strings"
)

// maxServices bounds a report on a host with a great many units.
const maxServices = 500

func serviceItem(name, state, text string) item {
	return item{Kind: "service", Key: "service:" + name, Name: name, State: state, StateText: text}
}

// parseSystemd reads `systemctl list-units --plain --no-legend`. Only what's running or has failed
// is kept, because a host has many units that are meant to be stopped.
func parseSystemd(out string) []item {
	var items []item
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.HasSuffix(fields[0], ".service") {
			continue
		}
		name := strings.TrimSuffix(fields[0], ".service")
		switch {
		case fields[2] == "failed":
			items = append(items, serviceItem(name, "critical", "Failed"))
		case fields[3] == "running":
			items = append(items, serviceItem(name, "ok", "Running"))
		}
	}
	return limitServices(items)
}

// parseWindowsServices reads `sc query`, whose blocks have SERVICE_NAME and a STATE line.
func parseWindowsServices(out string) []item {
	var items []item
	name := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if value, ok := strings.CutPrefix(line, "SERVICE_NAME:"); ok {
			name = strings.TrimSpace(value)
			continue
		}
		if value, ok := strings.CutPrefix(line, "STATE"); ok && name != "" {
			// Only the running ones: most Windows services are meant to start on demand.
			if strings.Contains(value, "RUNNING") {
				items = append(items, serviceItem(name, "ok", "Running"))
			}
			name = ""
		}
	}
	return limitServices(items)
}

// limitServices keeps failures first, so that a long list can never push one out.
func limitServices(items []item) []item {
	sort.SliceStable(items, func(a, b int) bool { return items[a].State == "critical" && items[b].State != "critical" })
	return items[:min(len(items), maxServices)]
}

func packageCount(count int, source string) []item {
	if count <= 0 {
		return nil
	}
	value := float64(count)
	return []item{{Kind: "status", Key: "packages", Name: "Installed packages", Value: &value, Attrs: map[string]string{"source": source}}}
}

// parseDF reads `df -k`, whose columns are filesystem, size, used, available, percent and mount point.
func parseDF(out string) []item {
	var items []item
	for i, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if i == 0 || len(fields) < 6 {
			continue
		}
		size, err1 := strconv.ParseFloat(fields[1], 64)
		used, err2 := strconv.ParseFloat(fields[2], 64)
		available, err3 := strconv.ParseFloat(fields[3], 64)
		if err1 != nil || err2 != nil || err3 != nil || used+available <= 0 {
			continue
		}
		mount := strings.Join(fields[5:], " ")
		percent := used / (used + available) * 100
		items = append(items, item{Kind: "storage", Key: "disk:" + mount, Name: mount, Value: &percent, Unit: "%",
			Attrs: map[string]string{"size_gb": strconv.FormatFloat(size*1024/1e9, 'f', 1, 64)}})
	}
	return items
}

// parseFreeBSDMemory reads sysctl values, one a line: total bytes, page size, then free, inactive and cache pages.
func parseFreeBSDMemory(out string) []item {
	fields := strings.Fields(out)
	if len(fields) < 5 {
		return nil
	}
	values := make([]float64, 5)
	for i := range values {
		v, err := strconv.ParseFloat(fields[i], 64)
		if err != nil {
			return nil
		}
		values[i] = v
	}
	total, page := values[0], values[1]
	if total <= 0 {
		return nil
	}
	available := (values[2] + values[3] + values[4]) * page
	used := (total - available) / total * 100
	return []item{{Kind: "memory", Key: "mem", Name: "Memory, from the agent", Value: &used, Unit: "%",
		Attrs: map[string]string{"total_mb": strconv.FormatFloat(total/(1<<20), 'f', 0, 64)}}}
}
