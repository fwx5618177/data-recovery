package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/session"
)

func runFileTest(t *testing.T, code int, command string, args ...string) map[string]any {
	t.Helper()
	var output bytes.Buffer
	got := fileCommand(t.Context(), command, args, &output)
	var result map[string]any
	if err := json.Unmarshal(output.Bytes(), &result); err != nil || got != code || result["exitCode"] != float64(code) || result["command"] != command || result["status"] == "" || (code != 0 && result["error"] == nil) {
		t.Fatalf("%s %v: code=%d result=%s err=%v", command, args, got, output.String(), err)
	}
	return result
}

func TestFileCommandsRejectAmbiguousOptions(t *testing.T) {
	for _, args := range [][]string{
		{"scan", "src", "--output"},
		{"scan", "src", "--output="},
		{"scan", "src", "--mode", "invalid"},
		{"scan", "src", "--output", "x", "--output", "y"},
		{"recover", "r", "--output", "d", "--fliter", "*.pdf"},
		{"recover", "r", "--output", "d", "--filter", "*.zip,"},
		{"recover", "r", "--output", "d", "--filter", "["},
		{"recover", "r", "--output", "d", "--filter", "--allow-same-disk"},
		{"recover", "r", "--output", "d", "--allow-same-disk=0"},
		{"recover", "r", "--output", "d", "--allow-same-disk", "x"},
		{"scan-and-recover", "r", "--output", "d", "--filter", ""},
		{"scan-resume", "dir", "--mode", "full"},
		{"usn-list", "src", "--max-bytes", "-3"},
		{"bitlocker-detect", "src", "other"},
		{"clone", "src", "--output", "out", "--max-bad-percent", "NaN"},
		{"clone", "src", "--output", "out", "--chunk-kib", "65536"},
	} {
		runFileTest(t, 2, args[0], args[1:]...)
	}
	for _, v := range [][]string{{"--allow-same-disk", "false"}, {"--allow-same-disk=false"}, nil} {
		o, err := parseFileOptions("recover", append([]string{"src", "--output", "dir"}, v...))
		if err != nil || o.recover.AllowSameDisk {
			t.Fatalf("same-disk bypass %v: %+v %v", v, o, err)
		}
	}
	o, err := parseFileOptions("recover", []string{"src", "--output", "dir", "--allow-same-disk"})
	if err != nil || !o.recover.AllowSameDisk {
		t.Fatal(err)
	}
}

func TestFileCommandsReportResumeAndRejectChangedSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "drive.img")
	var zipBytes bytes.Buffer
	z := zip.NewWriter(&zipBytes)
	w, err := z.Create("test.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write([]byte("one file")); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 4<<20)
	copy(raw, zipBytes.Bytes())
	if err = os.WriteFile(src, raw, 0600); err != nil {
		t.Fatal(err)
	}
	cp := filepath.Join(dir, "checkpoint")
	report := filepath.Join(dir, "report.json")
	out := filepath.Join(dir, "files")
	first := runFileTest(t, 0, "scan", src, "--mode=deep", "--output", report, "--checkpoint", cp)
	if first["filesFound"] != float64(1) {
		t.Fatal(first)
	}
	no := runFileTest(t, 3, "recover", report, "--filter", "*.pdf", "--output", out)
	if no["status"] != "no_match" || no["selected"] != float64(0) {
		t.Fatal(no)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("empty selection wrote output")
	}
	runFileTest(t, 1, "scan", src, "--output", report)
	runFileTest(t, 1, "scan-resume", cp, "--output", filepath.Join(dir, "completed.json"))
	store, err := session.NewStoreInDir(cp)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := store.Load()
	if err != nil || snap == nil || !snap.Completed || len(snap.Files) != 1 || snap.CarverResumeOffset == 0 {
		t.Fatalf("checkpoint=%+v err=%v", snap, err)
	}
	// Simulate an interruption before validation, after the final carver block.
	snap.Completed = false
	if err := store.Save(*snap); err != nil {
		t.Fatal(err)
	}
	next := filepath.Join(dir, "resumed.json")
	resume := runFileTest(t, 0, "scan-resume", cp, "--output", next, "--checkpoint", filepath.Join(dir, "next-cp"))
	if resume["filesFound"] != float64(1) || resume["resumeOffset"] != float64(snap.CarverResumeOffset) {
		t.Fatal(resume)
	}
	for i := 0; i < 2; i++ {
		saved := runFileTest(t, 0, "recover", next, "--output", out, "--filter=*.zip", "--allow-same-disk", "false")
		if saved["selected"] != float64(1) || saved["allowSameDisk"] != false {
			t.Fatal(saved)
		}
		if _, err := os.Stat(saved["manifest"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "manifest-2.json")); err != nil {
		t.Fatal(err)
	}
	runFileTest(t, 0, "scan-and-recover", src, "--mode=deep", "--output", filepath.Join(dir, "all"), "--filter=*.zip")
	raw[0] = 0
	if err := os.WriteFile(src, raw, 0600); err != nil {
		t.Fatal(err)
	}
	runFileTest(t, 1, "scan-resume", cp, "--output", filepath.Join(dir, "changed.json"))
}

func TestCloneAndDetectCommands(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "img")
	dst := filepath.Join(dir, "clone.img")
	raw := make([]byte, 12291)
	boot := raw[4096:]
	copy(boot[3:], "-FVE-FS-")
	binary.LittleEndian.PutUint16(boot[11:], 512)
	binary.LittleEndian.PutUint16(boot[510:], 0xaa55)
	if err := os.WriteFile(src, raw, 0600); err != nil {
		t.Fatal(err)
	}
	res := runFileTest(t, 0, "clone", src, "--output", dst, "--chunk-kib", "4")
	if res["bytesWritten"] != float64(len(raw)) {
		t.Fatal(res)
	}
	runFileTest(t, 1, "clone", src, "--output", dst)
	runFileTest(t, 1, "clone", src, "--output", src)
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("clone: %v", err)
	}
	fast := runFileTest(t, 0, "bitlocker-detect", dst)
	deep := runFileTest(t, 0, "bitlocker-detect", dst, "--deep")
	if len(fast["volumes"].([]any)) != 0 || len(deep["volumes"].([]any)) != 1 {
		t.Fatal(fast, deep)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var output bytes.Buffer
	if code := fileCommand(ctx, "clone", []string{src, "--output", dst}, &output); code != 130 {
		t.Fatal(code, output.String())
	}
}

// Minimal NTFS fixture. MFT entry 24 points to $Extend (11). $J contains
// a sparse prefix and one allocated sector. Entry 11 itself is not enumerated.
func TestUSNListReadsOnlyAllocatedJournalData(t *testing.T) {
	const sector = 512
	raw := make([]byte, 64*sector)
	u16, u32, u64 := binary.LittleEndian.PutUint16, binary.LittleEndian.PutUint32, binary.LittleEndian.PutUint64
	copy(raw[3:], "NTFS    ")
	u16(raw[11:], sector)
	raw[13] = 1
	u64(raw[0x28:], 64)
	u64(raw[0x30:], 2)
	raw[0x40] = 2
	entry := func(n int) []byte {
		f := raw[(2+2*n)*sector:][:1024]
		copy(f, "FILE")
		u16(f[0x14:], 56)
		u16(f[0x16:], 1)
		return f[56:]
	}
	root := entry(0)
	u32(root, 0x80)
	u32(root[4:], 72)
	root[8] = 1
	u16(root[0x20:], 64)
	u64(root[0x30:], 25*1024)
	copy(root[64:], []byte{0x11, 50, 2, 0})
	u32(root[72:], 0xffffffff)
	save := func() string {
		src := filepath.Join(t.TempDir(), "ntfs.img")
		if err := os.WriteFile(src, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return src
	}
	none := runFileTest(t, 0, "usn-list", save())
	if none["journalFound"] != false || none["scannedBytes"] != float64(0) {
		t.Fatal(none)
	}
	name := entry(24)
	u32(name, 0x30)
	u32(name[4:], 112)
	u32(name[16:], 82)
	u16(name[20:], 24)
	u64(name[24:], 11)
	name[24+64] = 8
	name[24+65] = 1
	for i, c := range "$UsnJrnl" {
		u16(name[24+66+i*2:], uint16(c))
	}
	ads := name[112:]
	u32(ads, 0x80)
	u32(ads[4:], 88)
	ads[8], ads[9] = 1, 2
	u16(ads[10:], 72)
	u16(ads[0x20:], 80)
	u64(ads[0x30:], 101*sector)
	copy(ads[72:], []byte{'$', 0, 'J', 0})
	copy(ads[80:], []byte{0x01, 100, 0x11, 1, 57, 0})
	u32(ads[88:], 0xffffffff)
	rec := raw[57*sector:]
	u32(rec, 64)
	u16(rec[4:], 2)
	u32(rec[0x28:], 0x200)
	u16(rec[0x38:], 2)
	u16(rec[0x3a:], 60)
	rec[60] = 'x'
	done := runFileTest(t, 0, "usn-list", save(), "--max-bytes", "2048")
	if done["journalFound"] != true || done["scannedBytes"] != float64(sector) || done["deletedCount"] != float64(1) {
		t.Fatal(done)
	}
	u16(rec[4:], 12)
	unknown := runFileTest(t, 1, "usn-list", save())
	if unknown["status"] != "partial" || unknown["deletedCount"] != float64(0) {
		t.Fatal(unknown)
	}
	u16(rec[4:], 2)
	raw = raw[:57*sector+160]
	short := runFileTest(t, 1, "usn-list", save())
	if short["scannedBytes"] != float64(160) || short["status"] != "partial" {
		t.Fatal(short)
	}
}

func TestRecoveryInputRejectsInvalidReports(t *testing.T) {
	dir := t.TempDir()
	report := filepath.Join(dir, "bad-report.json")
	output := filepath.Join(dir, "recovered")
	prefix := `{"mode":"full","completed":true,"drivePath":"/example.img","sourceFingerprint":"` + strings.Repeat("0", 64) + `",`
	for _, suffix := range []string{
		`"files":[],"files":[]}`, `"files":[],"drivePath":"untrusted"}`,
		`"files":[null]}`, `"files":[{"source":"carver","id":"a"},{"source":"carver","id":"a"}]}`,
		`"files":[],"allowSameDisk":true}`, `"files":[]} {}`, `"files":[{"unknown":true}]}`,
	} {
		if err := os.WriteFile(report, []byte(prefix+suffix), 0600); err != nil {
			t.Fatal(err)
		}
		runFileTest(t, 1, "recover", report, "--output", output)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("untrusted report created output")
	}
}

func TestFileCheckpointRefusesInvalidDirectory(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.img")
	if err := os.WriteFile(src, make([]byte, 4096), 0600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "scan.json")
	parent := filepath.Join(dir, "child")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{parent, parent + string(filepath.Separator) + ".." + string(filepath.Separator) + "escape"} {
		runFileTest(t, 1, "scan", src, "--mode", "deep", "--checkpoint", bad, "--output", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "escape")); !os.IsNotExist(err) {
		t.Fatal("checkpoint escaped")
	}
}
