//go:build linux || darwin

package cloudpublish

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestPublishRejectsFIFOWithoutWaitingForWriter(t *testing.T) {
	for _, kind := range []string{"archive.dr3", "webdav.json", "directory", "link-to-fifo"} {
		t.Run(kind, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "parent")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "archive.dr3")
			if kind == "webdav.json" {
				path = filepath.Join(dir, kind)
			}
			write(t, path, []byte("regular"))
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			// Simulate the exact interval between the callers' Lstat and open.
			fifo := path
			if kind == "directory" {
				fifo = dir
			}
			if err = os.Rename(fifo, fifo+".original"); err != nil {
				t.Fatal(err)
			}
			if kind == "link-to-fifo" {
				fifo = path + ".pipe"
			}
			if err = unix.Mkfifo(fifo, 0600); err != nil {
				t.Fatal(err)
			}
			if kind == "link-to-fifo" {
				if err = os.Symlink(filepath.Base(fifo), path); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() {
				f, e := openRegular(path, before)
				if f != nil {
					_ = f.Close()
				}
				done <- e
			}()
			select {
			case e := <-done:
				if e == nil {
					t.Fatal("accepted exchanged FIFO")
				}
			case <-time.After(2 * time.Second):
				// Unblock an accidental blocking open on regression.
				if fd, e := unix.Open(fifo, unix.O_RDWR|unix.O_NONBLOCK, 0); e == nil {
					_ = unix.Close(fd)
				}
				t.Fatal("waited for a FIFO writer")
			}
		})
	}
}
