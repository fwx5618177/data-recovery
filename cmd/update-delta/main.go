// Command update-delta builds a local patch. It does not sign or upload it.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	"data-recovery/internal/updater"
)

func main() {
	base := flag.String("base", "", "previous signed package or executable")
	target := flag.String("target", "", "new signed package")
	out := flag.String("out", "", "new .drdelta file")
	flag.Parse()
	if *base == "" || *target == "" || *out == "" || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	for _, p := range []*string{base, target, out} {
		abs, err := filepath.Abs(*p)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		*p = abs
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	d, err := updater.GenerateDelta(ctx, *base, *target, *out)
	cancel()
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(d)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
