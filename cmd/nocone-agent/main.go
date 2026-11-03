// Command nocone-agent reports what SNMP can't see from inside a host, on Linux, FreeBSD and Windows.
//
// It reads the API token from NOCONE_TOKEN rather than a flag, so it stays out of the process list.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type item struct {
	Kind      string            `json:"kind"`
	Key       string            `json:"key"`
	Name      string            `json:"name"`
	Value     *float64          `json:"value,omitempty"`
	Unit      string            `json:"unit,omitempty"`
	State     string            `json:"state,omitempty"`
	StateText string            `json:"state_text,omitempty"`
	Attrs     map[string]string `json:"attrs,omitempty"`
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
	items = append(items, services()...)
	items = append(items, packages()...)
	return items
}

// run gives a system tool a short time to answer. The commands are fixed, and take no input from outside.
func run(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).Output()
}
