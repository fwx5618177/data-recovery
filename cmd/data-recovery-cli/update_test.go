package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateCommandApprovalAndHelp(t *testing.T) {
	dir, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"HOME", "APPDATA", "USERPROFILE", "XDG_CONFIG_HOME"} {
		t.Setenv(k, dir)
	}
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "")
	run := func(code int, args ...string) object {
		t.Helper()
		var out, diagnostic bytes.Buffer
		got := updateCommand(t.Context(), args, &out, &diagnostic)
		if got != code {
			t.Fatalf("update %v returned %d: %s", args, got, diagnostic.String())
		}
		var r object
		if got == 0 && json.Unmarshal(out.Bytes(), &r) != nil {
			t.Fatal(out.String())
		}
		if got != 0 && (out.Len() != 0 || diagnostic.Len() == 0) {
			t.Fatal("invalid failure response")
		}
		return r
	}
	for _, action := range updateNames {
		s, ok := commandHelp("update", []string{action, "--help"})
		if !ok || !strings.Contains(s, "update "+action) {
			t.Fatal("missing help", action)
		}
		switch action {
		case "status", "check", "verify":
		default:
			run(2, action)
		}
	}
	run(2, "configure", "--mode", "silent")
	run(2, "configure", "--yes")
	run(2, "rollback", "--yes", "--path", "untrusted")
	run(2, "upgrade", "--yes", "--version", "bad")
	run(2, "download", "--yes", "--url", "https://example.invalid")
	run(1, "configure", "--yes", "--interval", "0")
	if r := run(0, "auto", "--yes"); r["reason"] != "disabled" {
		t.Fatal(r)
	}
	run(0, "configure", "--yes", "--channel", "canary", "--interval", "30", "--mode", "download")
	s := run(0, "status")["settings"].(map[string]any)
	if s["channel"] != "canary" || s["mode"] != "download" || s["intervalMinutes"] != float64(30) {
		t.Fatal(s)
	}
	run(1, "verify")
	run(0, "cancel", "--yes")
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "1")
	if r := run(0, "auto", "--yes"); r["reason"] != "disabled" {
		t.Fatal(r)
	}
}
