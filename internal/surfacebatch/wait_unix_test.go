//go:build linux || darwin

package surfacebatch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestWaitFIFOReplacementNeverBlocks(t *testing.T) {
	dir := t.TempDir()
	root, err := openTaskRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, "task.json")
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if info, e := root.Lstat("task.json"); e != nil || !info.Mode().IsRegular() {
		t.Fatal(e)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	// Model a replacement between the path check and the actual open.
	done := make(chan bool, 1)
	go func() {
		f, _, openErr := openRecord(root, "task.json")
		if f != nil {
			_ = f.Close()
		}
		r, dirErr := openTaskRoot(path)
		if r != nil {
			_ = r.Close()
		}
		done <- openErr != nil && dirErr != nil
	}()
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("accepted FIFO")
		}
	case <-time.After(2 * time.Second):
		if fd, e := unix.Open(path, unix.O_RDWR|unix.O_NONBLOCK, 0); e == nil {
			_ = unix.Close(fd)
		}
		t.Fatal("blocked on a substituted FIFO")
	}
}
