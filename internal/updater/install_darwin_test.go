package updater

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWholeBundleExchange(t *testing.T) {
	dir := isolateConfig(t)
	makeApp := func(name string) string {
		base := filepath.Join(dir, name+".app")
		for _, part := range []string{"MacOS/DataRecovery", "Resources/asset", "Info.plist"} {
			path := filepath.Join(base, "Contents", part)
			if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(path, []byte(name), 0700); e != nil {
				t.Fatal(e)
			}
		}
		return base
	}
	target, next := makeApp("installed"), makeApp("stage")
	original, err := stamp(target, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	newer, err := stamp(next, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	if err = exchangeProgram(target, next); err != nil {
		t.Fatal(err)
	}
	if !original.matches(next, "desktop") || !newer.matches(target, "desktop") {
		t.Fatal("bundle was not exchanged")
	}
	if err = os.WriteFile(filepath.Join(target, "Contents", "Resources", "asset"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if newer.matches(target, "desktop") {
		t.Fatal("changed resource accepted")
	}
}
