package main

import (
	"slices"
	"strings"
	"testing"
)

func TestVendorScanOptions(t *testing.T) {
	args := []string{"--exe", "HDTunePro.exe", "--exe-sha256", strings.Repeat("3", 64), "--output", "reports", "--serial", "SN12345", "--drive", "0", "--physical-drive", "3"}
	r, approval, err := parseHDTune(args)
	if err != nil || approval != "" || r.Drive != 0 || r.Physical != 3 || r.Quick || r.Wait != 43200 || r.Count != 1 {
		t.Fatal(r, approval, err)
	}
	for i := 0; i < len(args); i += 2 {
		if _, _, err = parseHDTune(slices.Delete(slices.Clone(args), i, i+2)); err == nil {
			t.Fatal("missing", args[i])
		}
	}
	for _, extra := range [][]string{{"--write"}, {"--args", "/OTHER"}, {"--count", "65"}, {"--wait-log-seconds", "5"}, {"--drive", "1"}, {"--quick", "--quick"}, {"--log", "existing"}} {
		if _, _, err = parseHDTune(append(slices.Clone(args), extra...)); err == nil {
			t.Fatal("unexpected option", extra)
		}
	}
	if _, err := localCommand([]string{"install-tool", "--tool", "other"}); err == nil {
		t.Fatal("unknown package")
	}
	if _, err := localCommand([]string{"install-tool", "--tool", "adb", "--source", "untrusted"}); err == nil {
		t.Fatal("unexpected source")
	}
	if _, err := localCommand([]string{"system", "--session"}); err == nil {
		t.Fatal("unexpected session")
	}
}
