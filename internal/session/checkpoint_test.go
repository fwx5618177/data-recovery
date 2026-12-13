package session

import (
	"encoding/json"
	"os"
	"testing"

	"data-recovery/internal/types"
)

func checkStore(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCheckpointsPersistAcrossReopenAndCompact(t *testing.T) {
	dir := t.TempDir()
	s := mustStore(t, dir)
	snap := Snapshot{DrivePath: "disk.img", Mode: "deep"}
	checkStore(t, s.Save(snap))
	for i, id := range []string{"a", "b", "c"} {
		checkStore(t, s.AppendFiles([]*types.RecoveredFile{{ID: id}}))
		checkStore(t, s.Compact())
		snap.CarverResumeOffset += 4096
		checkStore(t, s.Save(snap))
		s = mustStore(t, dir)
		got, err := s.Load()
		checkStore(t, err)
		if got == nil || len(got.Files) != i+1 || got.Files[i].ID != id || got.CarverResumeOffset != snap.CarverResumeOffset {
			t.Fatalf("after compact %d: %+v", i, got)
		}
	}
	b, err := os.ReadFile(s.Path())
	checkStore(t, err)
	var metadata Snapshot
	checkStore(t, json.Unmarshal(b, &metadata))
	if len(metadata.Files) > 0 {
		t.Fatal("metadata still contains all files")
	}
	checkStore(t, s.Clear())
	files, err := os.ReadDir(dir)
	checkStore(t, err)
	if len(files) != 0 {
		t.Fatalf("unreferenced files left: %v", files)
	}
}

func TestNewSessionDropsOldLogIncludingOnSameDrive(t *testing.T) {
	s := mustStore(t, t.TempDir())
	for _, path := range []string{"first", "first", "second"} {
		checkStore(t, s.Save(Snapshot{DrivePath: path, Files: []*types.RecoveredFile{}}))
		checkStore(t, s.AppendFiles([]*types.RecoveredFile{{ID: path}}))
		got, err := s.Load()
		checkStore(t, err)
		if len(got.Files) != 1 || got.Files[0].ID != path {
			t.Fatalf("stale files: %+v", got)
		}
	}
}

func TestMetadataSaveMigratesVersionTwo(t *testing.T) {
	s := mustStore(t, t.TempDir())
	checkStore(t, os.WriteFile(s.Path(), []byte(`{"version":2,"drivePath":"disk.img","files":[{"id":"a"}]}`), 0600))
	checkStore(t, os.WriteFile(s.LogPath(), []byte("{\"id\":\"b\"}\n"), 0600))
	checkStore(t, s.Save(Snapshot{DrivePath: "disk.img"}))
	got, err := s.Load()
	checkStore(t, err)
	if got == nil || len(got.Files) != 2 {
		t.Fatalf("lost previous data %+v", got)
	}
}

func TestCheckpointCannotSkipTruncatedLog(t *testing.T) {
	for _, remove := range []bool{true, false} {
		dir := t.TempDir()
		s := mustStore(t, dir)
		meta := Snapshot{DrivePath: "disk.img", Mode: "deep"}
		checkStore(t, s.Save(meta))
		checkStore(t, s.AppendFiles([]*types.RecoveredFile{{ID: "durable"}}))
		meta.CarverResumeOffset = 2048
		checkStore(t, s.Save(meta))
		if remove {
			checkStore(t, os.Remove(s.LogPath()))
		} else {
			checkStore(t, os.Truncate(s.LogPath(), 0))
		}
		s = mustStore(t, dir)
		got, err := s.Load()
		checkStore(t, err)
		if got == nil || got.CarverResumeOffset != 0 {
			t.Fatal("accepted incomplete log")
		}
		if err := s.Save(meta); err == nil {
			t.Fatal("advanced offset after losing log")
		}
	}
}
