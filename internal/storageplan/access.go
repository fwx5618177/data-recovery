package storageplan

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// AccessStats is a snapshot of filesystem timestamps, not a count of reads.
// Known and unknown observations together cover all eligible regular files.
type AccessStats struct {
	RecentFiles  int   `json:"recentFiles"`
	RecentBytes  int64 `json:"recentBytes"`
	ColdFiles    int   `json:"coldFiles"`
	ColdBytes    int64 `json:"coldBytes"`
	UnknownFiles int   `json:"unknownFiles"`
	UnknownBytes int64 `json:"unknownBytes"`
	LastAccessNs int64 `json:"lastAccessNs,omitempty"`
}

func (a *AccessStats) observe(at, cutoff, now time.Time, size int64) int64 {
	if !at.After(time.Unix(0, 0)) || at.After(now) {
		a.UnknownFiles++
		a.UnknownBytes += size
		return 0
	}
	if at.Before(cutoff) {
		a.ColdFiles++
		a.ColdBytes += size
	} else {
		a.RecentFiles++
		a.RecentBytes += size
	}
	a.LastAccessNs = max(a.LastAccessNs, at.UnixNano())
	return at.UnixNano()
}

func (a *AccessStats) add(b AccessStats) {
	a.RecentFiles += b.RecentFiles
	a.RecentBytes += b.RecentBytes
	a.ColdFiles += b.ColdFiles
	a.ColdBytes += b.ColdBytes
	a.UnknownFiles += b.UnknownFiles
	a.UnknownBytes += b.UnknownBytes
	a.LastAccessNs = max(a.LastAccessNs, b.LastAccessNs)
}

// DirectoryIdentity uses device and directory identifiers rather than
// mutable timestamps or file counts. It is scoped to the local machine.
func DirectoryIdentity(dir string) (string, error) {
	path, err := directory(dir)
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(filepath.Clean(path) + string(filepath.Separator) + ".")
	if err != nil {
		return "", err
	}
	defer root.Close()
	return rootIdentity(root, path)
}

func rootIdentity(root *os.Root, path string) (string, error) {
	f, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	here, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, here) || !eligible(st, st) {
		return "", errChanged
	}
	id, err := dirID(f)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("storageplan/directory/v1\x00" + runtime.GOOS + "\x00" + id))
	return hex.EncodeToString(sum[:]), nil
}
