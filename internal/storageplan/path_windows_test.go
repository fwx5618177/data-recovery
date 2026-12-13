package storageplan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestDirectoryWindowsShortAncestor(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "runneradmin test directory")
	const leaf = "selected directory"
	if err := os.MkdirAll(filepath.Join(parent, leaf), 0700); err != nil {
		t.Fatal(err)
	}
	long, err := filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	var buf [32768]uint16
	n, err := windows.GetShortPathName(p, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 || n >= uint32(len(buf)) {
		t.Fatal("GetShortPathName", n, err)
	}
	short := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(long, short) {
		t.Skip("the temporary volume does not issue DOS aliases")
	}
	canonical := filepath.Join(long, leaf)
	alias := filepath.Join(short, leaf)
	got, err := directory(alias)
	if err != nil || got != canonical {
		t.Fatalf("short ancestor %q resolved to %q, want %q, error %v", alias, got, canonical, err)
	}
	id, err := DirectoryIdentity(alias)
	if err != nil {
		t.Fatal(err)
	}
	if other, e := DirectoryIdentity(canonical); e != nil || id != other {
		t.Fatal("directory alias changed identity", e)
	}
	if _, err = Analyze(t.Context(), []string{canonical, alias}, 90); err == nil {
		t.Fatal("duplicate source alias accepted")
	}
	if _, _, err = previewDestination(filepath.Join(alias, "new"), []string{canonical}); err == nil {
		t.Fatal("alias bypassed source overlap protection")
	}
	dest, binding, err := PreviewDestination(filepath.Join(alias, "new"))
	if err != nil {
		t.Fatal(err)
	}
	if other, review, e := PreviewDestination(filepath.Join(canonical, "new")); e != nil || dest != other || binding != review {
		t.Fatal("directory alias changed approval", e)
	}
	root, err := CreateDestination(dest, binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = root.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDirectoryWindowsBlocksLinkAncestor(t *testing.T) {
	dir := t.TempDir()
	child := filepath.Join(dir, "ordinary")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, link); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("creating test symlinks requires developer mode or privilege")
		}
		t.Fatal(err)
	}
	for _, path := range []string{link, filepath.Join(link, "ordinary")} {
		if _, err := directory(path); !errors.Is(err, os.ErrInvalid) {
			t.Fatalf("did not reject link before resolving %q: %v", path, err)
		}
		if _, _, err := PreviewDestination(filepath.Join(path, "new")); err == nil {
			t.Fatal("accepted destination below reparse point")
		}
	}
}

func TestDirectoryWindowsBlocksDeviceAndStreamNames(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{`\\.\PhysicalDrive0`, `\\?\` + dir, `\\server\share`, filepath.Join(dir, "NUL"), dir + ":stream"} {
		if _, err := directory(path); err == nil {
			t.Fatalf("accepted invalid directory %q", path)
		}
	}
}
