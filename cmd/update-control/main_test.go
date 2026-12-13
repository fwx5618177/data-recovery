package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/updatecontrol"
	"data-recovery/internal/updater"
)

func TestAdminRoundTrip(t *testing.T) {
	dir := t.TempDir()
	release, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	online, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var output bytes.Buffer
	cmd := func(success bool, name string, args ...string) updatecontrol.Report {
		t.Helper()
		output.Reset()
		args = append([]string{name, "--state", filepath.Join(dir, "state")}, args...)
		if name != "init" && name != "serve" {
			args = append(args, "--channel", "stable")
		}
		err := run(t.Context(), args, &output)
		if (err == nil) != success {
			t.Fatalf("%s expected success=%v got %v", name, success, err)
		}
		var r updatecontrol.Report
		if success && name != "init" {
			if err := json.Unmarshal(output.Bytes(), &r); err != nil {
				t.Fatal(err)
			}
		}
		return r
	}
	initArgs := []string{"--release-pub", put("offline.pub", release), "--control-pub", put("online.pub", online)}
	cmd(true, "init", initArgs...)
	cmd(false, "init", initArgs...)
	cmd(false, "serve", "--listen", "0.0.0.0:8787")
	m := updater.Manifest{Schema: 1, Version: "v1.0.0", Channel: "stable", Sequence: 5, Rollout: 100, PublishedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour),
		Assets: []updater.ReleaseAsset{{OS: "linux", Arch: "amd64", Product: "cli", Name: "cli", SizeBytes: 3, SHA256: strings.Repeat("a", 64), URL: "https://example.invalid/cli"}}}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	pubArgs := []string{"--release", put("release.json", raw), "--signature", put("release.sig", ed25519.Sign(private, raw))}
	r := cmd(true, "publish", pubArgs...)
	if r.Sequence != 5 || r.Rollout != 1 || r.Policy.Step != 0 {
		t.Fatal("unsafe defaults", r)
	}
	cmd(false, "mark-good", "--expect", "5")
	cmd(false, "rollout", "--rollout", "100")
	cmd(true, "rollout", "--expect", "5", "--rollout", "100")
	cmd(false, "withdraw", "--expect", "5")
	cmd(true, "mark-good", "--expect", "6")
	cmd(true, "pause", "--expect", "7")
	cmd(true, "resume", "--expect", "8")
	cmd(true, "target", "--expect", "9", "--rules", put("rules.json", []byte(`{"allow":[],"deny":[],"minimumVersion":""}`)))
	r = cmd(true, "status")
	if r.Sequence != 10 || r.KnownGood != m.Version || !r.Serving || r.Paused || r.RollbackReady {
		t.Fatal("unexpected status", r)
	}
}
