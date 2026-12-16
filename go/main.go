package main

import (
	"log"
	"os"
	"slices"

	"github.com/acheronfail/nxkit/gui"
	"github.com/acheronfail/nxkit/lib/updater"
)

func main() {
	mode := ""
	if len(os.Args) == 2 {
		mode = os.Args[1]
	}
	if mode == updater.ApplyFlag {
		if err := updater.Apply(); err != nil {
			log.Fatal(err)
		}
		return
	}
	gui.StartGuiApp(gui.Options{
		Updated:      mode == updater.RestartFlag,
		UpdateFailed: mode == updater.FailedFlag,
		RandomPSS:    slices.Contains(os.Args, "--random-pss"),
	})
}
