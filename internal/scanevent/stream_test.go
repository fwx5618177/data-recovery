package scanevent

import (
	"errors"
	"testing"
	"time"

	"data-recovery/internal/types"
)

func TestStreamFlushDrainsAndCopies(t *testing.T) {
	var files []*types.RecoveredFile
	s := NewStream(func(batch []*types.RecoveredFile) error { files = append(files, batch...); return nil })
	defer s.Close()
	f := &types.RecoveredFile{ID: "A"}
	for i := 0; i < BatchSize*70+7; i++ {
		f.Offset = int64(i)
		s.Add(f)
	}
	f.ID = "changed"
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(files) != BatchSize*70+7 {
		t.Fatal(len(files))
	}
	for i, file := range files {
		if file.Offset != int64(i) || file.ID != "A" {
			t.Fatalf("file %d: %+v", i, file)
		}
	}
}

func TestStreamCheckpointFailureSticks(t *testing.T) {
	want := errors.New("disk full")
	count := 0
	s := NewStream(func(batch []*types.RecoveredFile) error {
		count++
		if count == 1 {
			return want
		}
		return nil
	})
	s.Add(&types.RecoveredFile{ID: "1"})
	if !errors.Is(s.Flush(), want) {
		t.Fatal("failed append not reported")
	}
	s.Add(&types.RecoveredFile{ID: "2"})
	if !errors.Is(s.Close(), want) || count != 2 {
		t.Fatal("failed append lost")
	}
	if !errors.Is(s.Close(), want) {
		t.Fatal("close should be idempotent")
	}
}

func TestMergeReadGaps(t *testing.T) {
	before := types.ScanProgress{SkippedBytes: 2, ZeroFilledBytes: 3}
	got := MergeProgress(before, types.ScanProgress{Phase: "validating"})
	if got.SkippedBytes != 2 || got.ZeroFilledBytes != 3 {
		t.Fatal(got)
	}
}

func TestStreamIdleBatchDoesNotWaitForNextFile(t *testing.T) {
	seen := make(chan string, 1)
	s := NewStream(func(files []*types.RecoveredFile) error {
		seen <- files[0].ID
		return nil
	})
	defer s.Close()
	s.Add(&types.RecoveredFile{ID: "idle"})
	select {
	case id := <-seen:
		if id != "idle" {
			t.Fatal(id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("idle batch was not flushed")
	}
}
