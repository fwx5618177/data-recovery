package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/recovery"
	"data-recovery/internal/session"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/types"
)

func fileAction(t *testing.T, args ...string) map[string]any {
	t.Helper()
	v, err := runFiles(t.Context(), args)
	if err != nil {
		t.Fatalf("%v failed: %v", args, err)
	}
	return v.(map[string]any)
}

func rejectFileAction(t *testing.T, args ...string) {
	t.Helper()
	if v, err := runFiles(t.Context(), args); err == nil {
		t.Fatalf("%v accepted: %v", args, v)
	}
}

func fixtureFiles(t *testing.T) (string, string, string, *targetrecovery.ReportDetails) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "drive.img")
	cp := filepath.Join(dir, "checkpoint")
	report := filepath.Join(dir, "report.json")
	raw := make([]byte, 4<<20)
	for i := range 3 {
		var b bytes.Buffer
		z := zip.NewWriter(&b)
		w, err := z.Create(fmt.Sprintf("file-%d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = fmt.Fprintf(w, "synthetic bytes %d", i); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		copy(raw[i*(1<<20):], b.Bytes())
	}
	if err := os.WriteFile(src, raw, 0600); err != nil {
		t.Fatal(err)
	}
	scan := runFileTest(t, 0, "scan", src, "--mode", "deep", "--checkpoint", cp, "--output", report)
	if scan["filesFound"] != float64(3) || scan["diagnostics"].(map[string]any)["badSectorCount"] != float64(0) {
		t.Fatal(scan)
	}
	info, err := targetrecovery.ReadReportDetails(t.Context(), report)
	if err != nil {
		t.Fatal(err)
	}
	return src, cp, report, info
}

func filesBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestFilesInspectPreviewAndExport(t *testing.T) {
	src, cp, report, info := fixtureFiles(t)
	dir := filepath.Dir(src)
	id := info.Snapshot.Files[0].ID
	rep := fileAction(t, "report", "--report", report, "--limit", "1", "--offset", "1")
	if rep["total"] != 3 || rep["hasMore"] != true || rep["reportSHA256"] != info.SHA256 || rep["diagnostics"].(*targetrecovery.Diagnostics).EncryptedCache != nil || rep["files"].([]*types.RecoveredFile)[0].ID != info.Snapshot.Files[1].ID {
		t.Fatal(rep)
	}
	state := fileAction(t, "session", "--checkpoint", cp)
	if state["total"] != 3 || state["completed"] != true || state["resumable"] != false {
		t.Fatal(state)
	}
	before := filesBytes(t, filepath.Join(cp, "session.json"))
	for _, record := range [][]string{{"--report", report}, {"--checkpoint", cp}} {
		a := append([]string{"preview", "--id", id, "--source", src, "--max-bytes", "4"}, record...)
		v := fileAction(t, a...)
		if v["base64"] != "UEsDBA==" || v["prefixSHA256"] != fmt.Sprintf("%x", sha256.Sum256([]byte("PK\x03\x04"))) || v["truncated"] != true {
			t.Fatal(v)
		}
		a[4] = report
		rejectFileAction(t, a...)
	}
	if !bytes.Equal(before, filesBytes(t, filepath.Join(cp, "session.json"))) {
		t.Fatal("preview changed session")
	}
	rejectFileAction(t, "preview", "--report", report, "--source", src, "--id", "missing")
	rejectFileAction(t, "preview", "--report", report, "--checkpoint", cp, "--source", src, "--id", id)
	rejectFileAction(t, "preview", "--report", report, "--source", src, "--id", id, "--max-bytes", "8388609")
	rejectFileAction(t, "report", "--report", report, "--limit", "0")
	rejectFileAction(t, "report", "--report", report, "--report", report)
	for i, a := range [][]string{{"timeline"}, {"timeline", "--format", "mactime"}, {"dfxml"}} {
		dest := filepath.Join(dir, fmt.Sprintf("export-%d.txt", i))
		cmd := append(a, "--report", report, "--output", dest)
		v := fileAction(t, cmd...)
		body := filesBytes(t, dest)
		if !bytes.Contains(body, []byte([]string{"\"found\"", "|X..X|", "<dfxml"}[i])) || v["sha256"] != fmt.Sprintf("%x", sha256.Sum256(body)) {
			t.Fatalf("%v %q", v, body)
		}
		rejectFileAction(t, cmd...)
		if !bytes.Equal(body, filesBytes(t, dest)) {
			t.Fatal("overwrote export")
		}
	}
	orig := runFileTest(t, 0, "recover", report, "--output", filepath.Join(dir, "all"))
	manifest := orig["manifest"].(string)
	saved := fileAction(t, "recovery-report", "--manifest", manifest, "--offset", "3")
	if orig["retryReceipt"] != retryReceipt(info.SHA256, saved["manifestSHA256"].(string), info.Snapshot) || saved["manifestSHA256"] != orig["manifestSHA256"] || saved["total"] != 3 || saved["hasMore"] != false {
		t.Fatal(orig, saved)
	}
	rejectFileAction(t, "retry", "--report", report, "--source", src, "--manifest", manifest, "--receipt", orig["retryReceipt"].(string), "--output", filepath.Join(dir, "none"), "--include-skipped")
	if err := os.WriteFile(src, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	rejectFileAction(t, "preview", "--report", report, "--source", src, "--id", id)
}

func TestFilesRetryBoundSelection(t *testing.T) {
	src, _, report, info := fixtureFiles(t)
	s := info.Snapshot
	dir := filepath.Dir(src)
	states := []recovery.FileRecoveryState{recovery.RecoveryStateFailed, recovery.RecoveryStateSuccess, recovery.RecoveryStateSkipped}
	var records []*recovery.FileRecoveryRecord
	for i, f := range s.Files {
		records = append(records, &recovery.FileRecoveryRecord{FileID: f.ID, FileName: f.FileName, Category: string(f.Category), Size: f.Size, State: states[i], CompletedAt: time.Now(), Message: "=unsafe", OutputPath: src})
	}
	manifest, err := recovery.ExportManifestJSON(records, s.Files, dir)
	if err != nil {
		t.Fatal(err)
	}
	res := &recovery.RecoveryResult{ManifestPath: manifest, ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(filesBytes(t, manifest))), Records: records}
	original := map[string]any{"reportSHA256": info.SHA256}
	recordRetryReceipt(res, s, original)
	csv := filepath.Join(dir, "files.csv")
	fileAction(t, "recovery-report", "--manifest", manifest, "--report", report, "--output", csv, "--limit", "1")
	if bytes.Count(filesBytes(t, csv), []byte("'=unsafe")) != 3 {
		t.Fatal("unsafe or paginated CSV export")
	}
	dest := filepath.Join(dir, "only-failed")
	cmd := []string{"retry", "--source", src, "--report", report, "--manifest", manifest, "--receipt", original["retryReceipt"].(string), "--output", dest}
	pre := fileAction(t, cmd...)
	if pre["status"] != "preview" || !slices.Equal(pre["ids"].([]string), []string{s.Files[0].ID}) {
		t.Fatal(pre)
	}
	more := fileAction(t, append(cmd, "--include-skipped")...)
	if more["selected"] != 2 || pre["approval"] == more["approval"] {
		t.Fatal(more)
	}
	approved := append(cmd, "--approve", pre["approval"].(string))
	rejectFileAction(t, append(approved, "--include-skipped")...)
	for index, value := range map[int]string{2: report, 8: strings.Repeat("0", 64), 10: filepath.Join(dir, "other"), 12: "wrong"} {
		bad := slices.Clone(approved)
		bad[index] = value
		rejectFileAction(t, bad...)
	}
	mb := filesBytes(t, manifest)
	if err = os.WriteFile(manifest, append(slices.Clone(mb), ' '), 0600); err != nil {
		t.Fatal(err)
	}
	rejectFileAction(t, approved...)
	if err = os.WriteFile(manifest, mb, 0600); err != nil {
		t.Fatal(err)
	}
	old := filesBytes(t, src)
	if err = os.Rename(src, src+".saved"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(src, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	rejectFileAction(t, approved...)
	if _, e := os.Stat(dest); !os.IsNotExist(e) {
		t.Fatal("unapproved or invalid source created output")
	}
	if err = os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(src+".saved", src); err != nil {
		t.Fatal(err)
	}
	v := fileAction(t, approved...)
	if v["selected"] != 1 || v["status"] != "complete" || v["retryReceipt"] == nil || !bytes.Equal(old, filesBytes(t, src)) {
		t.Fatal(v)
	}
	retry := fileAction(t, "recovery-report", "--manifest", v["manifest"].(string))
	entry := retry["files"].([]*recovery.ManifestEntry)[0]
	if retry["total"] != 1 || entry.FileID != s.Files[0].ID || entry.State != recovery.RecoveryStateSuccess || !bytes.Equal(filesBytes(t, entry.OutputPath), old[entry.Offset:entry.Offset+entry.Size]) {
		t.Fatal(retry)
	}
	rejectFileAction(t, approved...)
	var m recovery.Manifest
	if err = json.Unmarshal(mb, &m); err != nil {
		t.Fatal(err)
	}
	m.Files[0].Offset++
	if _, err = matchManifest(&m, s); err == nil {
		t.Fatal("changed offset accepted")
	}
	m.Files[0].FileID = m.Files[1].FileID
	b, err := json.Marshal(&m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manifest, b, 0600); err != nil {
		t.Fatal(err)
	}
	rejectFileAction(t, "recovery-report", "--manifest", manifest)
}

func TestFilesCompatibilityAndReadOnly(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "missing")
	rejectFileAction(t, "session", "--checkpoint", input)
	if _, err := os.Stat(input); !os.IsNotExist(err) {
		t.Fatal("inspection initialized a session")
	}
	r := targetrecovery.Report{ScanResult: &types.ScanResult{}, Mode: "quick", Completed: true, DrivePath: input, SourceFingerprint: strings.Repeat("a", 64)}
	path := filepath.Join(dir, "old.json")
	if err := targetrecovery.WriteReport(path, r); err != nil {
		t.Fatal(err)
	}
	v := fileAction(t, "report", "--report", path)
	if v["diagnostics"].(*targetrecovery.Diagnostics) != nil || v["total"] != 0 {
		t.Fatal(v)
	}
	r.Diagnostics = &targetrecovery.Diagnostics{BadSectorCount: 2, Truncated: true, BadSectors: []disk.BadSector{{Offset: 4096, Size: 512}}, EncryptedCache: &disk.CacheStats{Hits: 7}}
	updated := filepath.Join(dir, "new.json")
	if err := targetrecovery.WriteReport(updated, r); err != nil {
		t.Fatal(err)
	}
	diag := fileAction(t, "report", "--report", updated)["diagnostics"].(*targetrecovery.Diagnostics)
	if diag.BadSectorCount != 2 || diag.EncryptedCache.Hits != 7 || !diag.Truncated {
		t.Fatal(diag)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runFiles(ctx, []string{"report", "--report", path}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "cp")
	store, err := session.NewStoreInDir(cp)
	if err != nil {
		t.Fatal(err)
	}
	snap := session.Snapshot{DrivePath: input, Mode: "deep", SourceFingerprint: r.SourceFingerprint}
	if err = store.Save(snap); err != nil {
		t.Fatal(err)
	}
	if err = store.AppendFiles([]*types.RecoveredFile{{ID: "one", Source: "carver"}}); err != nil {
		t.Fatal(err)
	}
	if m := fileAction(t, "session", "--checkpoint", cp); m["resumable"] != true || m["total"] != 1 {
		t.Fatal(m)
	}
	if err = os.Remove(store.LogPath()); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(path, store.LogPath()); err == nil {
		rejectFileAction(t, "session", "--checkpoint", cp)
	}
}
