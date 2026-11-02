// Command nocone-sim runs simulated SNMP devices for development.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Pingomni/nocone/internal/simulator"
)

func main() {
	count := flag.Int("devices", 3, "number of devices")
	base := flag.Int("port", 16100, "UDP port of the first device")
	ports := flag.Int("ports", 24, "ports per device")
	community := flag.String("community", "public", "SNMP community")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sites := []string{"Frankfurt", "London", "Singapore", "New York", "São Paulo"}
	for i := range *count {
		cfg := simulator.Config{
			Addr:      fmt.Sprintf("127.0.0.1:%d", *base+i),
			Community: *community,
			Name:      fmt.Sprintf("sim-switch-%02d", *base-16100+i+1),
			Location:  sites[(*base-16100+i)%len(sites)],
			Ports:     *ports,
			DownPorts: []int{*ports - (*base-16100+i)%3},
			PeakBps:   8e9 / float64(*base-16100+i+1),
		}
		if _, err := simulator.Start(ctx, cfg); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%s listening on %s, community %q\n", cfg.Name, cfg.Addr, *community)
	}
	<-ctx.Done()
}
