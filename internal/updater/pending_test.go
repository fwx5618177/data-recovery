package updater

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func isolateConfig(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"XDG_CONFIG_HOME", "APPDATA", "HOME", "USERPROFILE"} {
		t.Setenv(key, base)
	}
	return base
}

func TestInstallerPendingIsolation(t *testing.T) {
	isolateConfig(t)
	root, err := configDir()
	if err != nil {
		t.Fatal(err)
	}
	legacy := filepath.Join(root, "data-recovery", "update.pending", "manifest.json")
	if err = os.MkdirAll(filepath.Dir(legacy), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(legacy, []byte(`{"version":"v3.4.5","binaryPath":"unknown"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, product := range []string{"desktop", "cli"} {
		if p, e := LoadPendingFor(product); e != nil || p != nil {
			t.Fatal("accepted old pending", p, e)
		}
	}
	if e := SavePending(Pending{Version: "v3.4.5", BinaryPath: legacy}); e == nil {
		t.Fatal("unsigned record accepted")
	}
	if _, e := PackageDir("desktop", "../bad"); e == nil {
		t.Fatal("directory traversal accepted")
	}
	if _, e := PackageDir("unknown", "v1.2.3"); e == nil {
		t.Fatal("unknown product")
	}
	dir, err := PackageDir("desktop", "v2.1.0")
	if err != nil {
		t.Fatal(err)
	}
	p := Pending{Product: "desktop", Version: "v2.1.0", AssetName: "fake", BinaryPath: filepath.Join(dir, "fake")}
	if err = os.Link(legacy, p.BinaryPath); err != nil {
		t.Fatal(err)
	}
	if f, e := OpenPackage(p); e == nil {
		f.Close()
		t.Fatal("hard link accepted")
	}
	if err = os.Remove(p.BinaryPath); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(legacy, p.BinaryPath); err == nil {
		if f, e := OpenPackage(p); e == nil {
			f.Close()
			t.Fatal("file link accepted")
		}
	}
	if err = ClearPendingFor("desktop"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(legacy); err != nil {
		t.Fatal("removed legacy data", err)
	}
}

func TestConcurrentInstallLock(t *testing.T) {
	isolateConfig(t)
	unlock, err := lockUpdate("cli", "install.lock")
	if err != nil {
		t.Fatal(err)
	}
	if e := launchGuard("cli"); e == nil {
		t.Error("normal process passed a running installation")
	}
	if e := launchGuard("desktop"); e != nil {
		t.Error("unrelated launch blocked", e)
	}
	if other, e := lockUpdate("cli", "install.lock"); e == nil {
		other()
		t.Error("parallel installer passed")
	}
	unlock()
	if e := launchGuard("cli"); e != nil {
		t.Fatal("orphaned lock blocked startup", e)
	}
	if _, e := lockUpdate("cli", "../bad.lock"); !errors.Is(e, errInvalidUpdate) {
		t.Error(e)
	}
}

func TestPausedDesktopRejectsInstallerEntrypoints(t *testing.T) {
	args := os.Args
	t.Cleanup(func() { os.Args = args })
	for _, flag := range []string{applyFlag, oldApplyFlag, healthFlag} {
		os.Args = []string{"desktop", flag}
		if handled, err := RunDesktopHelper(true); !handled || !errors.Is(err, errUnsafePath) {
			t.Fatal(flag, handled, err)
		}
	}
	os.Args = []string{"desktop"}
	if handled, err := RunDesktopHelper(true); handled || err != nil {
		t.Fatal(handled, err)
	}
}
