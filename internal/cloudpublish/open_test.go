package cloudpublish

import (
	"data-recovery/internal/safefile"
	"os"
	"path/filepath"
	"testing"
)

// Even a link back to the original inode must fail. A SameFile comparison
// on the opened handle alone would pass in this case.
func TestPublishRejectsExchangedLink(t *testing.T) {
	for _, kind := range []string{"file", "directory"} {
		t.Run(kind, func(t *testing.T) {
			d := t.TempDir()
			dir := filepath.Join(d, "reviewed")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "webdav.json")
			write(t, path, []byte(configJSON))
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			swap := path
			if kind == "directory" {
				swap = dir
			}
			if err = os.Rename(swap, swap+".original"); err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(filepath.Base(swap)+".original", swap); err != nil {
				t.Skipf("symlinks unavailable: %v", err)
			}
			if f, err := safefile.OpenNoFollow(path); err == nil {
				_ = f.Close()
				t.Fatal("opened an exchanged link")
			}
			if f, err := openRegular(path, before); err == nil {
				_ = f.Close()
				t.Fatal("accepted an exchanged link")
			}
			if _, err := loadTargets(path); err == nil {
				t.Fatal("accepted linked configuration")
			}
		})
	}
}

func TestPublishRejectsExchangedRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "archive.dr3")
	write(t, path, []byte("original"))
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, path+".original"); err != nil {
		t.Fatal(err)
	}
	write(t, path, []byte("unapproved"))
	if f, err := openRegular(path, before); err == nil {
		_ = f.Close()
		t.Fatal("opened different file")
	}
}
