package recovery

import (
	"data-recovery/internal/ntfs"
	"testing"
)

func TestUSNHintIDs(t *testing.T) {
	seen := map[string]bool{}
	for _, ev := range []ntfs.DeletedFileEvent{
		{Version: 2, MFTEntry: 42, FileName: "a.jpg"},
		{Version: 2, MFTEntry: 42, FileName: "b.jpg"},
		{Version: 3, MFTEntry: -1, FileID128: "01", FileName: "a.jpg"},
		{Version: 3, MFTEntry: -1, FileID128: "02", FileName: "a.jpg"},
	} {
		id := usnHintID(0, ev)
		if seen[id] || usnHintID(4096, ev) == id || id != usnHintID(0, ev) {
			t.Fatal(id)
		}
		seen[id] = true
	}
}
