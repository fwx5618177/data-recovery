package recovery

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/raid"
	"data-recovery/internal/types"
)

func replaceBacking(t *testing.T, path string, data []byte) {
	t.Helper()
	st, err := os.Stat(path)
	requireSourceOK(t, err)
	requireSourceOK(t, os.Rename(path, path+".old"))
	requireSourceOK(t, os.WriteFile(path, data, 0600))
	requireSourceOK(t, os.Chtimes(path, st.ModTime(), st.ModTime()))
}

func requireRejectedSource(t *testing.T, e *Engine, id string) {
	t.Helper()
	if _, err := e.ReadFilePreview(id, 32); err == nil {
		t.Error("accepted stale preview")
	}
	r, err := e.Recover([]string{id}, t.TempDir(), RecoverCallbacks{})
	if err == nil && (r == nil || r.Succeeded != 0 || len(r.Records) != 1 || r.Records[0].State != RecoveryStateFailed || r.Records[0].OutputPath != "") {
		t.Fatalf("stale source marked recovered %+v", r)
	}
}

func TestSpecialAndroidReplacement(t *testing.T) {
	var data bytes.Buffer
	data.WriteString("ANDROID BACKUP\n4\n0\nnone\n")
	tw := tar.NewWriter(&data)
	requireSourceOK(t, tw.WriteHeader(&tar.Header{Name: "shared/video", Size: 7, Mode: 0600, Typeflag: tar.TypeReg}))
	_, err := tw.Write([]byte("content"))
	requireSourceOK(t, err)
	requireSourceOK(t, tw.WriteHeader(&tar.Header{Name: "invalid", Typeflag: tar.TypeLink, Linkname: "shared/video"}))
	requireSourceOK(t, tw.Close())
	path := filepath.Join(t.TempDir(), "device.ab")
	requireSourceOK(t, os.WriteFile(path, data.Bytes(), 0600))
	e := NewEngine()
	defer e.Shutdown()
	files, err := e.ScanAndroidBackup(t.Context(), path, "", nil, nil)
	requireSourceOK(t, err)
	if len(files) != 1 {
		t.Errorf("published non-file entry %d", len(files))
	}
	assertSourceBytes(t, e, files[0].ID, []byte("content"))
	replaceBacking(t, path, bytes.Replace(data.Bytes(), []byte("content"), []byte("changed"), 1))
	requireRejectedSource(t, e, files[0].ID)
}

func TestSpecialRAIDMemberReplacement(t *testing.T) {
	image := make([]byte, 4<<20)
	copy(image, reviewZip(t))
	path := reviewImage(t, image)
	array, err := raid.NewReader(raid.Config{Level: raid.Level1, Disks: []disk.DiskReader{disk.NewReader(path), nil}})
	requireSourceOK(t, err)
	requireSourceOK(t, array.Open())
	e := NewEngine()
	defer e.Shutdown()
	r, err := e.ScanWithReader(array, types.ScanDeep, ScanCallbacks{})
	requireSourceOK(t, err)
	requireSourceOK(t, array.Close())
	if len(r.Files) == 0 {
		t.Fatal("empty fixture")
	}
	id := r.Files[0].ID
	if _, err = e.ReadFilePreview(id, 32); err != nil {
		t.Fatal(err)
	}
	image[1<<20]++
	replaceBacking(t, path, image)
	requireRejectedSource(t, e, id)
}

type mockRemote struct {
	*bytes.Reader
	metadata []int64
	mod      time.Time
}

func (m *mockRemote) Metadata() (int64, time.Time, error) {
	size := m.metadata[0]
	m.metadata = m.metadata[1:]
	return size, m.mod, nil
}
func (m *mockRemote) Close() error { return nil }

func TestSpecialNASChangedWhileReading(t *testing.T) {
	now := time.Unix(1711111111, 0)
	candidate := &types.RecoveredFile{Size: 4, ModifiedTime: &now}
	for _, tc := range []struct {
		sizes []int64
		mod   time.Time
		ok    bool
	}{
		{[]int64{4, 4}, now, true},
		{[]int64{5}, now, false},
		{[]int64{4}, now.Add(time.Second), false},
		{[]int64{4, 6}, now, false},
	} {
		remote := &mockRemote{bytes.NewReader([]byte("test")), tc.sizes, tc.mod}
		var dst bytes.Buffer
		idle := time.NewTimer(time.Minute)
		err := copyRemoteFile(candidate, remote, &dst, idle)
		idle.Stop()
		if (err == nil) != tc.ok || tc.ok && dst.String() != "test" {
			t.Fatalf("wrong change detection %+v: %v", tc, err)
		}
	}
	remote := &mockRemote{bytes.NewReader([]byte("test")), []int64{4, 6}, now}
	idle := time.NewTimer(time.Minute)
	defer idle.Stop()
	err := copyRemoteFile(candidate, remote, &previewSink{limit: 1}, idle)
	if err == nil || errors.Is(err, errPreviewComplete) {
		t.Fatal("accepted a partial preview of a changed source")
	}
}

func TestSpecialLocalCopyReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	requireSourceOK(t, os.WriteFile(path, []byte("first"), 0600))
	e := NewEngine()
	defer e.Shutdown()
	requireSourceOK(t, e.ScanLocalDirectory(t.Context(), dir, "adb-pull", nil))
	id := e.Results().Files[0].ID
	assertSourceBytes(t, e, id, []byte("first"))
	replaceBacking(t, path, []byte("other"))
	requireRejectedSource(t, e, id)
}
