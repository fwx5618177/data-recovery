package storageplan

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAccessEstimatesIndependentOfArchive(t *testing.T) {
	src, out := testDirs(t)
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-200 * 24 * time.Hour)
	recent := now.Add(-24 * time.Hour)
	put := func(dir, name, contents string, access, modified time.Time) {
		t.Helper()
		p := sample(t, dir, name, []byte(contents), false)
		if err := os.Chtimes(p, access, modified); err != nil {
			t.Fatal(err)
		}
	}
	put(src[0], "old-but-read", "abc", recent, old)
	put(src[0], "new-but-unread", "ab", old, recent)
	put(src[1], "future", "abcd", now.Add(24*time.Hour), recent)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	want := AccessStats{RecentFiles: 1, RecentBytes: 3, ColdFiles: 1, ColdBytes: 2, LastAccessNs: recent.UnixNano()}
	unknown := AccessStats{UnknownFiles: 1, UnknownBytes: 4}
	if inv.Volumes[0].Access != want || inv.Volumes[1].Access != unknown {
		t.Fatal("incorrect per-directory observations", inv.Volumes)
	}
	want.add(unknown)
	if inv.Access != want || len(inv.Cold) != 1 || inv.ColdBytes != 3 || inv.Cold[0].Path != "old-but-read" || inv.Cold[0].AccessedNs != recent.UnixNano() {
		t.Fatal("access time changed the candidate list", inv.Access, inv.Cold)
	}
	if _, err = PrepareOutputs(inv, out); err != nil {
		t.Fatal(err)
	}
	inv.Access = AccessStats{}
	inv.Volumes[0].Access = AccessStats{}
	inv.Cold[0].AccessedNs = old.UnixNano()
	b, err := json.Marshal(inv.Cold[0].archiveMetadata())
	if err != nil || bytes.Contains(b, []byte("accessedNs")) || inv.digest() != inv.Digest {
		t.Fatal("volatile access time affected approved data", err)
	}
	if _, err = Archive(t.Context(), inv, out, []byte("access-only-test")); err != nil {
		t.Fatal("reading source data invalidated the approval", err)
	}
}

func TestAccessTimeBoundaries(t *testing.T) {
	var stats AccessStats
	now := time.Now()
	cutoff := now.Add(-24 * time.Hour)
	for _, at := range []time.Time{{}, time.Unix(0, 0), now.Add(time.Second)} {
		if stats.observe(at, cutoff, now, 5) != 0 {
			t.Fatal("accepted unknown timestamp")
		}
	}
	stats.observe(cutoff, cutoff, now, 4)
	stats.observe(cutoff.Add(-time.Nanosecond), cutoff, now, 2)
	if stats != (AccessStats{RecentFiles: 1, RecentBytes: 4, ColdFiles: 1, ColdBytes: 2, UnknownFiles: 3, UnknownBytes: 15, LastAccessNs: cutoff.UnixNano()}) {
		t.Fatal(stats)
	}
}

func TestDirectoryIdentityTracksObjectNotContent(t *testing.T) {
	src, _ := testDirs(t)
	id := func(dir string) string {
		t.Helper()
		value, err := DirectoryIdentity(dir)
		if err != nil || len(value) != 64 {
			t.Fatal("missing identity", err)
		}
		return value
	}
	first := id(src[0])
	sample(t, src[0], "file", []byte("contents"), false)
	inv, err := Analyze(t.Context(), src, 180)
	if err != nil || inv.Volumes[0].Identity != first || inv.Volumes[1].Identity == first {
		t.Fatal("wrong directory identity", err)
	}
	moved := src[0] + "-old"
	if err = os.Rename(src[0], moved); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(src[0], 0700); err != nil {
		t.Fatal(err)
	}
	if id(moved) != first || id(src[0]) == first {
		t.Fatal("directory replacement not detected")
	}
	if _, err = DirectoryIdentity(filepath.Join(moved, "file")); err == nil {
		t.Fatal("regular file has directory identity")
	}
	if os.Symlink(moved, src[0]+"-link") == nil {
		if _, err = DirectoryIdentity(src[0] + "-link"); err == nil {
			t.Fatal("accepted linked directory")
		}
	}
}
