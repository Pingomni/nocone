// Command nocone-agent reports what SNMP can't see from inside a Linux host.
//
// It reads the API token from NOCONE_TOKEN rather than a flag, so it stays out of the process list.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type item struct {
	Kind  string            `json:"kind"`
	Key   string            `json:"key"`
	Name  string            `json:"name"`
	Value *float64          `json:"value,omitempty"`
	Unit  string            `json:"unit,omitempty"`
	Attrs map[string]string `json:"attrs,omitempty"`
}

func main() {
	server := flag.String("server", "", "NOCOne address, such as https://nocone.example.com")
	device := flag.String("device", "", "this host's device ID in NOCOne")
	interval := flag.Duration("interval", time.Minute, "how often to report")
	once := flag.Bool("once", false, "report once and exit")
	flag.Parse()
	token := os.Getenv("NOCONE_TOKEN")
	if *server == "" || *device == "" || token == "" {
		log.Fatal("--server, --device and the NOCONE_TOKEN environment variable are required")
	}
	if !strings.HasPrefix(*server, "https://") && !strings.HasPrefix(*server, "http://127.0.0.1") {
		log.Fatal("--server must use https, so that the token isn't sent in clear text")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	client := &http.Client{Timeout: 20 * time.Second}
	url := strings.TrimRight(*server, "/") + "/api/v1/devices/" + *device + "/agent"
	for {
		if err := report(ctx, client, url, token); err != nil {
			log.Printf("report failed: %v", err)
			if *once {
				os.Exit(1)
			}
		}
		if *once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(*interval):
		}
	}
}

func report(ctx context.Context, client *http.Client, url, token string) error {
	body, err := json.Marshal(map[string]any{"items": collect()})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("server answered with status %d", res.StatusCode)
	}
	return nil
}

func collect() []item {
	var items []item
	items = append(items, memory()...)
	items = append(items, load()...)
	items = append(items, disks()...)
	return items
}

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
