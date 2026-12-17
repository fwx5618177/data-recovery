package main

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"data-recovery/internal/testutil"
	"data-recovery/internal/updatecontrol"
	"data-recovery/internal/updater"
)

// Real CLI, two independent signers, a live local controller and the actual
// platform installer. Seed the cache so the test never needs a public origin.
func TestCLIUpgradeLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two CLI binaries")
	}
	check := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	base, e := filepath.EvalSymlinks(t.TempDir())
	check(e)
	release, k, e := ed25519.GenerateKey(rand.Reader)
	check(e)
	online, o, e := ed25519.GenerateKey(rand.Reader)
	check(e)
	ctx := t.Context()
	stateDir := filepath.Join(base, "control")
	check(updatecontrol.Init(ctx, stateDir, release, online))
	store, e := updatecontrol.Open(ctx, stateDir)
	check(e)
	defer store.Close()
	handler, e := store.Handler(o)
	check(e)
	server := httptest.NewServer(handler)
	defer server.Close()
	binary := "data-recovery-cli"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	// Keep the test installation separate from the control server and
	// user cache. Elevated Windows runners must not install in default TEMP.
	binDir := filepath.Join(base, "bin")
	check(os.Mkdir(binDir, 0700))
	testutil.ProtectInstallFixture(t, binDir)
	exe := filepath.Join(binDir, binary)
	build := func(path, v string) {
		t.Helper()
		prefix := " -X data-recovery/internal/updater."
		pin := base64.StdEncoding.EncodeToString
		flags := "-s -w" + prefix + "Version=" + v + prefix + "EmbeddedPublicKey=" + pin(release) + prefix + "ControlPublicKey=" + pin(online) + prefix + "ControlURL=" + server.URL
		cmd := exec.CommandContext(ctx, "go", "build", "-ldflags", flags, "-o", path, ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build: %v: %s", err, out)
		}
	}
	build(exe, "v1.0.0")
	testutil.ProtectInstallFixture(t, exe)
	next := filepath.Join(base, "next-"+binary)
	build(next, "v2.0.0")
	for _, key := range []string{"XDG_CONFIG_HOME", "APPDATA", "HOME", "USERPROFILE"} {
		t.Setenv(key, base)
	}
	t.Setenv("DATA_RECOVERY_NO_AUTO_UPDATE", "")
	publish := func(seq int64, version, file string) {
		t.Helper()
		dir, e := updater.PackageDir("cli", version)
		check(e)
		body, e := os.ReadFile(file)
		check(e)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, e := w.CreateHeader(&zip.FileHeader{Name: binary, Method: zip.Store})
		check(e)
		_, e = f.Write(body)
		check(e)
		check(w.Close())
		check(os.WriteFile(filepath.Join(dir, "cli.zip"), buf.Bytes(), 0600))
		a := updater.ReleaseAsset{Product: "cli", OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "cli.zip", URL: "https://example.invalid/cli.zip", SizeBytes: int64(buf.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}
		now := time.Now().UTC()
		raw, e := json.Marshal(updater.Manifest{Schema: 1, Channel: "stable", Version: version, Sequence: seq, Assets: []updater.ReleaseAsset{a}, Rollout: 100, PublishedAt: now.Add(-time.Minute), ExpiresAt: now.Add(48 * time.Hour)})
		check(e)
		check(store.Publish(ctx, "stable", raw, ed25519.Sign(k, raw), 100, updatecontrol.DefaultPolicy()))
	}
	publish(1, "v1.0.0", exe)
	change := func(action string) {
		r, e := store.Status(ctx, "stable")
		check(e)
		check(store.Change(ctx, "stable", action, r.Sequence, 0))
	}
	change("mark-good")
	publish(2, "v2.0.0", next)
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, append([]string{"update"}, args...)...)
		var diagnostic bytes.Buffer
		cmd.Stderr = &diagnostic
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, diagnostic.String())
		}
		if !json.Valid(out) {
			t.Fatalf("invalid response: %s", out)
		}
		return out
	}
	wait := func(version, status string) {
		t.Helper()
		deadline := time.Now().Add(75 * time.Second)
		for time.Now().Before(deadline) {
			out, err := exec.CommandContext(ctx, exe, "update", "status").Output()
			var state updater.UpdateStatus
			if err == nil && json.Unmarshal(out, &state) == nil && state.LastInstall != nil && state.LastInstall.Status != "installing" {
				if state.Version != version || state.LastInstall.Status != status {
					t.Fatalf("expected %s %s: %s", version, status, out)
				}
				return
			}
			time.Sleep(150 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for %s %s", version, status)
	}
	run("configure", "--mode", "silent", "--telemetry=true", "--yes")
	run("download", "--yes", "--version", "v2.0.0")
	// Pausing withdraws the pending selection. Keep the verified package
	// identity now, before the automatic retry stages it again on resume.
	verified := run("verify")
	change("pause")
	if e = exec.CommandContext(ctx, exe, "update", "apply", "--yes").Run(); e == nil {
		t.Fatal("paused version was applied")
	}
	change("resume")
	// Reproduce a helper that exited between writing the installation
	// record and replacing the binary. The next scheduled command must
	// reuse the signed package and enforce the platform's install policy.
	dir, err := updater.PendingDirFor("cli")
	check(err)
	interrupted, err := json.Marshal(struct {
		Last updater.InstallStatus `json:"last"`
	}{Last: updater.InstallStatus{
		Product: "cli", PreviousVersion: "v1.0.0", Version: "v2.0.0",
		Status: "installing", Time: time.Now().Add(-6 * time.Minute).UTC().Format(time.RFC3339Nano),
	}})
	check(err)
	check(os.WriteFile(filepath.Join(dir, "installation.json"), interrupted, 0600))
	wait("v1.0.0", "failed")
	if testutil.UserOwnedInstallChildren(t, binDir) {
		// The runner is elevated but newly created staging directories belong
		// to the unprivileged user. Check the refusal and preservation of both
		// the installed executable and the verified retry package.
		before, err := os.ReadFile(exe)
		check(err)
		out, err := exec.CommandContext(ctx, exe, "update", "auto", "--yes").CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("[UPDATE_UNSAFE_PATH]")) {
			t.Fatalf("expected rejection of user-owned workspace: %v: %s", err, out)
		}
		after, err := os.ReadFile(exe)
		check(err)
		if !bytes.Equal(before, after) || !bytes.Equal(verified, run("verify")) {
			t.Fatal("rejected installation changed the executable or pending update")
		}
		wait("v1.0.0", "failed")
		return
	}
	run("auto", "--yes")
	wait("v2.0.0", "installed")
	run("flush", "--yes")
	report, e := store.Status(ctx, "stable")
	check(e)
	if report.Total.Installed != 1 {
		t.Fatalf("missing event: %+v", report.Total)
	}
	change("rollback")
	var offer updater.CheckResult
	check(json.Unmarshal(run("check"), &offer))
	if !offer.Rollback || !offer.Required || !offer.HasUpdate {
		t.Fatalf("expected mandatory rollback: %+v", offer)
	}
	run("upgrade", "--yes")
	wait("v1.0.0", "installed")
	// A package signed for another version must fail the executable handshake.
	publish(3, "v3.0.0", next)
	run("upgrade", "--yes")
	wait("v1.0.0", "rolled-back")
	run("flush", "--yes")
	report, e = store.Status(ctx, "stable")
	check(e)
	if report.Total.Crashed != 1 {
		t.Fatalf("missing launch failure: %+v", report.Total)
	}
}
