// Desktop bootloader and the local capture-report child commands.
package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"

	appcore "data-recovery/cmd/data-recovery"
	"data-recovery/internal/importcli"
)

//go:embed all:frontend/dist
var assets embed.FS

func main() {
	runCaptureChild()
	os.Exit(appcore.Run(assets))
}

// Only these three verbs may run as a window-capture subprocess. Use the
// already running executable rather than trusting a neighbouring binary.
// Return before Wails initialisation, elevation or the updater.
func runCaptureChild() {
	if len(os.Args) < 2 {
		return
	}
	var result any
	var err error
	switch os.Args[1] {
	case "surface-log-check":
		result, err = importcli.LogCheck(os.Args[2:])
	case "surface-import":
		result, err = importcli.Import(os.Args[2:])
	case "surface-verify":
		result, err = importcli.Verify(os.Args[2:])
	default:
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err = json.NewEncoder(os.Stdout).Encode(result); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
