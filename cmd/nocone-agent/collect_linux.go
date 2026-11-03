package main

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func memory() []item {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return nil
	}
	defer file.Close()
	values := map[string]float64{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 {
			if n, err := strconv.ParseFloat(fields[1], 64); err == nil {
				values[strings.TrimSuffix(fields[0], ":")] = n
			}
		}
	}
	if values["MemTotal"] <= 0 {
		return nil
	}
	used := (values["MemTotal"] - values["MemAvailable"]) / values["MemTotal"] * 100
	return []item{{Kind: "memory", Key: "mem", Name: "Memory, from the agent", Value: &used, Unit: "%",
		Attrs: map[string]string{"total_mb": strconv.FormatFloat(values["MemTotal"]/1024, 'f', 0, 64)}}}
}

func load() []item {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(data))
	var out []item
	for i, name := range []string{"1 minute", "5 minutes", "15 minutes"} {
		if i < len(fields) {
			if n, err := strconv.ParseFloat(fields[i], 64); err == nil {
				out = append(out, item{Kind: "load", Key: "load:" + strconv.Itoa(i), Name: "Load, " + name, Value: &n})
			}
		}
	}
	return out
}

// pseudoFilesystems hold no real data, so reporting them is only noise.
var pseudoFilesystems = map[string]bool{"proc": true, "sysfs": true, "tmpfs": true, "devtmpfs": true, "devpts": true, "cgroup": true, "cgroup2": true, "overlay": true, "squashfs": true, "securityfs": true, "pstore": true, "debugfs": true, "tracefs": true, "bpf": true, "mqueue": true, "hugetlbfs": true, "configfs": true, "fusectl": true, "autofs": true, "ramfs": true, "binfmt_misc": true, "nsfs": true, "efivarfs": true, "rpc_pipefs": true}

func disks() []item {
	file, err := os.Open("/proc/self/mounts")
	if err != nil {
		return nil
	}
	defer file.Close()
	var out []item
	seen := map[string]bool{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || pseudoFilesystems[fields[2]] || seen[fields[1]] {
			continue
		}
		seen[fields[1]] = true
		var stat syscall.Statfs_t
		if err := syscall.Statfs(fields[1], &stat); err != nil || stat.Blocks == 0 {
			continue
		}
		size := float64(stat.Blocks) * float64(stat.Bsize)
		// Space reserved for root isn't available to anyone else, so this matches what df shows.
		inUse := float64(stat.Blocks) - float64(stat.Bfree)
		used := inUse / (inUse + float64(stat.Bavail)) * 100
		out = append(out, item{Kind: "storage", Key: "disk:" + fields[1], Name: fields[1], Value: &used, Unit: "%",
			Attrs: map[string]string{"filesystem": fields[2], "size_gb": strconv.FormatFloat(size/1e9, 'f', 1, 64)}})
	}
	return out
}

func services() []item {
	out, err := run("systemctl", "list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager")
	if err != nil {
		return nil // no systemd here, which is normal
	}
	return parseSystemd(string(out))
}

func packages() []item {
	for _, tool := range [][]string{{"dpkg-query", "-W", "-f", ".\\n"}, {"rpm", "-qa"}} {
		if out, err := run(tool[0], tool[1:]...); err == nil {
			return packageCount(strings.Count(string(out), "\n"), tool[0])
		}
	}
	return nil
}
