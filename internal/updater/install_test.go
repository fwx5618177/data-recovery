package updater

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A disposable copy of this test executable exercises the real parent,
// installer and restarted process. Never target the running test binary.
func TestMain(m *testing.M) {
	mode := os.Getenv("DR_TEST_INSTALLER_CHILD")
	if mode == "" {
		os.Exit(m.Run())
	}
	if len(os.Args) != 2 {
		os.Exit(80)
	}
	Version = os.Getenv("DR_TEST_PREVIOUS")
	EmbeddedPublicKey = os.Getenv("DR_TEST_SIGNER")
	product := os.Getenv("DR_TEST_PRODUCT")
	if os.Args[1] == healthFlag {
		Version = os.Getenv("DR_TEST_NEXT")
	}
	handled, err := RunHelper(product)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(81)
	}
	if handled {
		os.Exit(0)
	}
	if InHealthCheck() {
		switch mode {
		case "hang":
			time.Sleep(time.Minute)
		case "crash":
			os.Exit(82)
		}
		if ReportHealthy(product) != nil || InHealthCheck() {
			os.Exit(83)
		}
		if mode == "crash-after-proof" {
			os.Exit(84)
		}
		os.Exit(0)
	}
	switch os.Args[1] {
	case "update":
		err = StartUpdate(product)
	case "rollback":
		err = StartRollback(product)
	case "locked":
		_, err = lockUpdate(product, "install.lock")
		if err != nil {
			os.Exit(86)
		}
		os.Exit(0)
	default:
		os.Exit(87)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(88)
	}
	os.Exit(0)
}

func TestInstallerHealth(t *testing.T) {
	isolateConfig(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DR_TEST_NEXT", "v2.0.0")
	t.Setenv("DR_TEST_PRODUCT", "cli")
	for _, mode := range []string{"ok", "hang", "crash", "crash-after-proof", "wrong-version"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("DR_TEST_INSTALLER_CHILD", mode)
			timeout := 10 * time.Second
			if mode == "hang" {
				timeout = 150 * time.Millisecond
			}
			v := "v2.0.0"
			if mode == "wrong-version" {
				v = "v1.0.0"
			}
			e := checkLaunch(self, "cli", v, timeout, time.Second)
			if (e == nil) != (mode == "ok") {
				t.Fatal(mode, e)
			}
		})
	}
	t.Setenv("DR_TEST_PRODUCT", "desktop")
	t.Setenv("DR_TEST_INSTALLER_CHILD", "crash-after-proof")
	if e := checkLaunch(self, "desktop", "v2.0.0", 10*time.Second, 2*time.Second); e == nil {
		t.Fatal("desktop crash accepted")
	}
	t.Setenv("DR_TEST_PRODUCT", "cli")
	cmd := exec.Command(self, "locked")
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	if e := launchGuard("cli"); e != nil {
		t.Fatal("lock held after exit", e)
	}
}

func mockSignedInstaller(t *testing.T, sign ed25519.PrivateKey, file, version string, seq int64) Pending {
	t.Helper()
	dir, err := PackageDir("cli", version)
	if err != nil {
		t.Fatal(err)
	}
	name := "test-installer"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(dir, name)
	if err = copyHelper(file, path); err != nil {
		t.Fatal(err)
	}
	hash, err := executableHash(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	asset := ReleaseAsset{Product: "cli", OS: runtime.GOOS, Arch: runtime.GOARCH, Name: name, SHA256: hash, SizeBytes: st.Size(), URL: "https://example.invalid/test"}
	policy := Manifest{Schema: 1, Channel: "stable", Sequence: seq, Version: version, PublishedAt: time.Now().Add(-time.Minute).UTC(), ExpiresAt: time.Now().Add(time.Hour).UTC(), Rollout: 100, Assets: []ReleaseAsset{asset}}
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	if err = policyState("cli", policy, true); err != nil {
		t.Fatal(err)
	}
	return Pending{Version: version, BinaryPath: path, Product: "cli", OS: asset.OS, Arch: asset.Arch, Channel: policy.Channel, URL: asset.URL, AssetName: name, SHA256: hash, SizeBytes: st.Size(), Manifest: string(raw), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(sign, raw))}
}

func TestSignedIndependentInstaller(t *testing.T) {
	if testing.Short() {
		t.Skip("parent and independent installer process integration")
	}
	base := isolateConfig(t)
	if !protectedParent(base) {
		if runtime.GOOS != "windows" {
			t.Fatal("test fixture lacks a protected temporary directory")
		}
		t.Skip("covered by TestWindowsProtectedInstaller for an elevated service")
	}
	runSignedIndependentInstaller(t, base)
}

func runSignedIndependentInstaller(t *testing.T, base string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(base, helperFilename())
	if err = copyHelper(self, exe); err != nil {
		t.Fatal(err)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	savedKey, savedVersion := EmbeddedPublicKey, Version
	t.Cleanup(func() { EmbeddedPublicKey, Version = savedKey, savedVersion })
	EmbeddedPublicKey = base64.StdEncoding.EncodeToString(pub)
	t.Setenv("DR_TEST_SIGNER", EmbeddedPublicKey)
	t.Setenv("DR_TEST_PRODUCT", "cli")
	run := func(mode, action, from, to, want string) {
		t.Helper()
		t.Setenv("DR_TEST_INSTALLER_CHILD", mode)
		t.Setenv("DR_TEST_PREVIOUS", from)
		t.Setenv("DR_TEST_NEXT", to)
		// Resolve the file ID on the open handle before the helper replaces it.
		current, e := payloadOpen(exe)
		if e != nil {
			t.Fatal(e)
		}
		before, e := current.Stat()
		if e = errors.Join(e, current.Close()); e != nil {
			t.Fatal(e)
		}
		cmd := exec.Command(exe, action)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatal("launcher", e, string(out))
		}
		deadline := time.Now().Add(45 * time.Second)
		for {
			st, e := LastInstall("cli")
			if e != nil {
				t.Fatal(e)
			}
			if st != nil && st.Status != "installing" && launchGuard("cli") == nil {
				if st.Version != to || st.PreviousVersion != from || st.Status != want {
					t.Fatal(st)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("installer timeout", st)
			}
			time.Sleep(100 * time.Millisecond)
		}
		after, e := os.Stat(exe)
		if e != nil || os.SameFile(before, after) != (want == "rolled-back") {
			t.Fatal("wrong installed identity", e)
		}
		if p, e := LoadPendingFor("cli"); p != nil || e != nil {
			t.Fatal("pending replay", p, e)
		}
	}
	p := mockSignedInstaller(t, key, self, "v2.0.0", 2)
	if err = SavePending(p); err != nil {
		t.Fatal(err)
	}
	run("ok", "update", "v1.0.0", p.Version, "installed")
	p3 := mockSignedInstaller(t, key, self, "v3.0.0", 3)
	if err = SavePending(p3); err != nil {
		t.Fatal(err)
	}
	run("crash", "update", p.Version, p3.Version, "rolled-back")
	if err = SavePending(p3); err != nil {
		t.Fatal(err)
	}
	run("ok", "update", p.Version, p3.Version, "installed")
	Version = p3.Version
	if !RollbackAvailable("cli") {
		t.Fatal("verified rollback unavailable")
	}
	run("ok", "rollback", p3.Version, p.Version, "installed")
	installed, e := InstalledPackage("cli")
	if e != nil || installed == nil || installed.Version != p.Version {
		t.Fatal(installed, e)
	}
	if err = os.WriteFile(p.BinaryPath, []byte("unverified"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = InstalledPackage("cli"); err == nil {
		t.Fatal("unverified historical package")
	}
}

func TestActivationRejectsReplacement(t *testing.T) {
	base := isolateConfig(t)
	if !protectedParent(base) {
		t.Skip("unsafe temp on elevated Windows")
	}
	target, stage := filepath.Join(base, "current"), filepath.Join(base, "stage")
	for _, p := range []string{target, stage} {
		if err := os.WriteFile(p, []byte(p), 0700); err != nil {
			t.Fatal(err)
		}
	}
	old, err := stamp(target, "cli")
	if err != nil {
		t.Fatal(err)
	}
	next, err := stamp(stage, "cli")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(stage, []byte("unverified"), 0700); err != nil {
		t.Fatal(err)
	}
	state := installation{}
	p := Pending{Product: "cli", Version: "v2.0.0"}
	err = activate(target, stage, old, next, p, &state, func(string) error { t.Fatal("ran changed stage"); return nil })
	if !errors.Is(err, errUnsafePath) {
		t.Fatal(err)
	}
	got, e := os.ReadFile(target)
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(got)) != old.content {
		t.Fatal("destination changed")
	}
}
