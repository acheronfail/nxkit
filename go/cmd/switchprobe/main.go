// Command switchprobe prints the catalog and diagnostics from a paired companion.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/acheronfail/nxkit/lib/switchlink"
)

func main() {
	address := flag.String("listen", "", "local IPv4 address to listen on")
	usb := flag.Bool("usb", false, "connect to NXKit Companion over USB")
	flag.Parse()
	if *usb && *address != "" {
		fmt.Fprintln(os.Stderr, "Choose either -usb or -listen.")
		os.Exit(2)
	}
	if !*usb && *address == "" {
		addresses, err := switchlink.LANAddresses()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		fmt.Fprintf(os.Stderr, "Use -usb or select a local IPv4 address with -listen. Available addresses %s\n", strings.Join(addresses, ", "))
		os.Exit(2)
	}
	start := switchlink.StartUSB
	if !*usb {
		start = func() (*switchlink.Session, error) { return switchlink.Start(*address) }
	}
	if err := run(start); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(start func() (*switchlink.Session, error)) error {
	session, err := start()
	if err != nil {
		return err
	}
	defer session.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	pairing := session.Snapshot()
	if pairing.Transport == "USB" {
		fmt.Fprintln(os.Stderr, "Connect a USB data cable and press Y in NXKit Companion.")
	} else {
		if pairing.DiscoveryName != "" {
			fmt.Fprintf(os.Stderr, "Find %s on the Switch.\n", pairing.DiscoveryName)
		}
		fmt.Fprintln(os.Stderr, "Manual pairing address", pairing.Address)
		fmt.Fprintln(os.Stderr, "First-time pairing code", pairing.PairCode)
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	encoder := json.NewEncoder(os.Stdout)
	connected := false
	var revision uint64
	var diagnostics string
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			snapshot := session.Snapshot()
			if snapshot.Closed {
				fmt.Fprintln(os.Stderr, "Switch disconnected")
				return nil
			}
			if snapshot.Connected != connected {
				connected = snapshot.Connected
				if connected {
					fmt.Fprintln(os.Stderr, "Switch connected")
					session.RefreshCatalog()
				} else {
					fmt.Fprintln(os.Stderr, "Connection interrupted")
				}
			}
			if snapshot.Diagnostics != diagnostics {
				diagnostics = snapshot.Diagnostics
				lines := strings.Split(diagnostics, "\n")
				fmt.Fprintln(os.Stderr, lines[len(lines)-1])
			}
			if snapshot.CatalogRevision != revision {
				revision = snapshot.CatalogRevision
				if err := encoder.Encode(snapshot.Titles); err != nil {
					return err
				}
			}
		}
	}
}
