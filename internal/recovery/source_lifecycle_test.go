package recovery

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/aes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/crypto/xts"

	"data-recovery/internal/apfs"
	"data-recovery/internal/bitlocker"
	"data-recovery/internal/disk"
	"data-recovery/internal/luks"
	"data-recovery/internal/raid"
	"data-recovery/internal/types"
)

func requireSourceOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func assertSourceBytes(t *testing.T, e *Engine, id string, want []byte) {
	t.Helper()
	preview, err := e.ReadFilePreview(id, len(want)-1)
	requireSourceOK(t, err)
	if !bytes.Equal(preview, want[:len(want)-1]) {
		t.Fatalf("preview %q", preview)
	}
	r, err := e.Recover([]string{id}, t.TempDir(), RecoverCallbacks{})
	requireSourceOK(t, err)
	if r.Succeeded != 1 || len(r.Records) != 1 {
		t.Fatalf("recovery %+v", r)
	}
	got, err := os.ReadFile(r.Records[0].OutputPath)
	requireSourceOK(t, err)
	if !bytes.Equal(got, want) || r.Records[0].Size != int64(len(want)) {
		t.Fatalf("content %q, record %+v", got, r.Records[0])
	}
}

// Both readers must preserve the partition offset, decryption transform and
// RAID layout after the caller has closed every scan handle.
func TestEncryptedRAIDPreviewAndRecovery(t *testing.T) {
	key := []byte("0123456789abcdefABCDEF0123456789")
	cipher, err := xts.NewCipher(aes.NewCipher, key)
	requireSourceOK(t, err)
	for _, kind := range []string{"bitlocker", "luks"} {
		t.Run(kind, func(t *testing.T) {
			e := NewEngine()
			defer e.Shutdown()
			data := make([]byte, 4*512)
			for i := 0; i < 3; i++ {
				plain := bytes.Repeat([]byte{byte('a' + i)}, 512)
				cipher.Encrypt(data[(i+1)*512:(i+2)*512], plain, uint64(i))
			}
			path := filepath.Join(t.TempDir(), "member.img")
			requireSourceOK(t, os.WriteFile(path, data, 0600))
			array, err := raid.NewReader(raid.Config{Level: raid.Level1, Disks: []disk.DiskReader{nil, disk.NewReader(path)}})
			requireSourceOK(t, err)
			requireSourceOK(t, array.Open())
			switch kind {
			case "bitlocker":
				c, err := bitlocker.NewXTSCipher(key, 512)
				requireSourceOK(t, err)
				r, err := bitlocker.NewDecryptingReader(array, c, "logical")
				requireSourceOK(t, err)
				r.SetVolumeOffset(512)
				e.reader = r
			case "luks":
				c, err := luks.NewSectorCipher("aes", "xts-plain64", key)
				requireSourceOK(t, err)
				r, err := luks.NewDecryptedReader(luks.DecryptedReaderConfig{Underlying: array, PayloadOff: 512, Cipher: c})
				requireSourceOK(t, err)
				e.reader = r
			}
			size, err := e.reader.Size()
			requireSourceOK(t, err)
			if size != 3*512 {
				t.Fatalf("logical size=%d", size)
			}
			requireSourceOK(t, array.Close())
			if paths := e.backingPaths(); !slices.Equal(paths, []string{path}) {
				t.Fatalf("physical members=%v", paths)
			}
			e.results = []*types.RecoveredFile{{ID: "f", Source: "apfs", FileName: "note", Size: 6}}
			e.apfsSources = map[string]apfsRecoverySource{"f": {LogicalSize: 6, BlockSize: 512, Extents: []apfs.FileExtentRecord{
				{PhysicalBlock: 2, Length: 2},
				{PhysicalBlock: 0, Length: 1, LogicalOffset: 2},
				{PhysicalBlock: 1, Length: 512, LogicalOffset: 3},
			}}}
			assertSourceBytes(t, e, "f", []byte("cc\x00bbb"))
		})
	}
}

func TestIOSBackupSourceLifecycle(t *testing.T) {
	dir := t.TempDir()
	requireSourceOK(t, os.WriteFile(filepath.Join(dir, "Manifest.plist"), []byte(`<plist version="1.0"><dict><key>IsEncrypted</key><false/></dict></plist>`), 0600))
	const id = "ab123456789"
	requireSourceOK(t, os.Mkdir(filepath.Join(dir, id[:2]), 0700))
	requireSourceOK(t, os.WriteFile(filepath.Join(dir, id[:2], id), []byte("contents"), 0600))
	db, err := sql.Open("sqlite", filepath.Join(dir, "Manifest.db"))
	requireSourceOK(t, err)
	defer db.Close()
	tx, err := db.BeginTx(t.Context(), nil)
	requireSourceOK(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(t.Context(), "CREATE TABLE Files (fileID TEXT, domain TEXT, relativePath TEXT, flags INTEGER, file BLOB)")
	requireSourceOK(t, err)
	_, err = tx.ExecContext(t.Context(), "INSERT INTO Files VALUES (?, 'HomeDomain', 'note.txt', 1, NULL)", id)
	requireSourceOK(t, err)
	requireSourceOK(t, tx.Commit())
	requireSourceOK(t, db.Close())

	e := NewEngine()
	defer e.Shutdown()
	files, err := e.ScanIOSBackup(t.Context(), dir, "", nil, nil)
	requireSourceOK(t, err)
	if len(files) != 1 || len(e.Results().Files) != 1 {
		t.Fatalf("files=%+v", files)
	}
	assertSourceBytes(t, e, files[0].ID, []byte("contents"))

	next := t.TempDir()
	requireSourceOK(t, os.WriteFile(filepath.Join(next, "note"), []byte("local"), 0600))
	requireSourceOK(t, e.ScanLocalDirectory(t.Context(), next, "adb-pull", nil))
	if len(e.iosSessions) != 0 || len(e.iosSources) != 0 || len(e.GetLastRecoveryResult()) != 0 || len(e.Results().Files) != 1 {
		t.Fatal("previous backup leaked across scans")
	}
	if _, err := e.ReadFilePreview(files[0].ID, 1); err == nil {
		t.Fatal("stale preview accepted")
	}
	assertSourceBytes(t, e, e.Results().Files[0].ID, []byte("local"))
}

func TestAndroidBatchPreservesRepeatedNames(t *testing.T) {
	var b bytes.Buffer
	b.WriteString("ANDROID BACKUP\n4\n0\nnone\n")
	tw := tar.NewWriter(&b)
	for _, value := range []string{"first", "second"} {
		requireSourceOK(t, tw.WriteHeader(&tar.Header{Name: "apps/com.example/files/note", Mode: 0600, Size: int64(len(value)), Typeflag: tar.TypeReg}))
		_, err := tw.Write([]byte(value))
		requireSourceOK(t, err)
	}
	requireSourceOK(t, tw.Close())
	path := filepath.Join(t.TempDir(), "input.ab")
	requireSourceOK(t, os.WriteFile(path, b.Bytes(), 0600))
	e := NewEngine()
	defer e.Shutdown()
	files, err := e.ScanAndroidBackup(t.Context(), path, "", nil, nil)
	requireSourceOK(t, err)
	if len(files) != 2 || files[0].ID == files[1].ID {
		t.Fatalf("files=%+v", files)
	}
	assertSourceBytes(t, e, files[1].ID, []byte("second"))
	r, err := e.Recover([]string{files[1].ID, files[0].ID}, t.TempDir(), RecoverCallbacks{})
	requireSourceOK(t, err)
	if r.Succeeded != 2 {
		t.Fatalf("result %+v", r)
	}
	for i, want := range []string{"first", "second"} {
		got, err := os.ReadFile(r.Records[i].OutputPath)
		requireSourceOK(t, err)
		if string(got) != want {
			t.Fatalf("record %d has %q", i, got)
		}
	}
}

func TestStopRecoveryAtLastProgressRetainsRecords(t *testing.T) {
	dir := t.TempDir()
	requireSourceOK(t, os.WriteFile(filepath.Join(dir, "note.txt"), []byte("file"), 0600))
	e := NewEngine()
	defer e.Shutdown()
	requireSourceOK(t, e.ScanLocalDirectory(t.Context(), dir, "local-copy", nil))
	id := e.Results().Files[0].ID
	_, err := e.Recover([]string{id}, t.TempDir(), RecoverCallbacks{OnProgress: func(p types.RecoveryProgress) {
		if p.Current == p.Total {
			if err := e.ScanLocalDirectory(t.Context(), dir, "local-copy", nil); err == nil {
				t.Fatal("source replaced during recovery")
			}
			e.StopRecovery()
		}
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	records := e.GetLastRecoveryResult()
	if len(records) != 1 || records[0].State != RecoveryStateSuccess {
		t.Fatalf("records=%+v", records)
	}
	assertSourceBytes(t, e, id, []byte("file"))
}
