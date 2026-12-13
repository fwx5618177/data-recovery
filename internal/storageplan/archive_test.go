package storageplan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func sample(t *testing.T, dir, name string, b []byte, cold bool) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0600); err != nil {
		t.Fatal(err)
	}
	if cold {
		m := time.Now().Add(-240 * 24 * time.Hour).Truncate(time.Second)
		if err := os.Chtimes(p, m, m); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func testDirs(t *testing.T) ([]string, []string) {
	t.Helper()
	d := t.TempDir()
	src := []string{filepath.Join(d, "source"), filepath.Join(d, "Nextcloud")}
	for _, dir := range src {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return src, []string{filepath.Join(d, "a"), filepath.Join(d, "b"), filepath.Join(d, "c")}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAnalyzeOnlyExplicitDirectories(t *testing.T) {
	src, _ := testDirs(t)
	sample(t, src[0], "a.docx", []byte("annual"), true)
	sample(t, src[0], "hot.pdf", []byte("fresh"), false)
	sample(t, src[1], "photo.jpg", []byte("image"), true)
	sample(t, src[1], ".placeholder.icloud", []byte("cloud"), true)
	sample(t, filepath.Dir(src[0]), "unrelated/secret", []byte("not authorized"), true)
	skips := 1
	if os.Symlink(filepath.Join(filepath.Dir(src[0]), "unrelated"), filepath.Join(src[0], "link")) == nil {
		skips++
	}
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	if inv.Files != 3 || inv.Bytes != 16 || inv.ColdFiles != 2 || inv.ColdBytes != 11 || inv.Skipped != skips || len(inv.Cold) != 2 || inv.Volumes[1].CloudHint != "Nextcloud" || len(inv.Categories) != 2 || inv.Categories[0].Bytes != 11 || len(inv.Recommendations) < 3 {
		t.Fatalf("unexpected inventory %#v", inv)
	}
	if inv.Cold[0].Path != "a.docx" || inv.Cold[1].Root != 1 {
		t.Fatal(inv.Cold)
	}
	inv.Volumes[0].AvailableBytes++
	if inv.digest() != inv.Digest {
		t.Fatal("free-space changes invalidated the selected files")
	}
	sample(t, src[0], "hot.pdf", []byte("modified hot file"), false)
	again, err := Analyze(t.Context(), src, 90)
	if err != nil || again.Digest != inv.Digest {
		t.Fatal("unstable digest", err)
	}
	if _, err = Analyze(t.Context(), []string{src[0], src[0]}, 90); err == nil {
		t.Fatal("duplicate source")
	}
	if _, err = Analyze(t.Context(), []string{src[0], filepath.Dir(src[0])}, 90); err == nil {
		t.Fatal("nested sources")
	}
	if _, err = Analyze(t.Context(), src, 0); err == nil {
		t.Fatal("zero cutoff")
	}
	if skips > 1 {
		if _, err = Analyze(t.Context(), []string{filepath.Join(src[0], "link")}, 90); err == nil {
			t.Fatal("accepted linked root")
		}
	}
}

func TestEncryptedRoundTrip(t *testing.T) {
	src, outputs := testDirs(t)
	password := []byte("synthetic-test-password")
	data := bytes.Repeat([]byte("PRIVATE-CONTENTS"), chunkSize/16+23)
	original := sample(t, src[0], "reports/年报.xlsx", data, true)
	sample(t, src[0], "reports.txt", []byte("nested path sorting"), true)
	sample(t, src[0], "hot.pdf", []byte("keep local"), false)
	sample(t, src[1], "reports/年报.xlsx", []byte("other root"), true)
	sample(t, src[1], "empty", nil, true)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Archive(t.Context(), inv, outputs, password); !errors.Is(err, errChanged) {
		t.Fatal("unreviewed archive was accepted", err)
	}
	preview := inv.Digest
	if _, err = PrepareOutputsContext(t.Context(), inv, outputs); err != nil {
		t.Fatal(err)
	}
	wantHash := sha256.Sum256(data)
	if inv.Digest == preview || inv.Cold[0].SHA256 != hex.EncodeToString(wantHash[:]) {
		t.Fatal("missing content binding")
	}
	reviewed := inv.Digest
	if _, err = PrepareOutputs(inv, outputs); err != nil || reviewed != inv.Digest {
		t.Fatal("unstable content approval", err)
	}
	receipt, err := Archive(t.Context(), inv, outputs, password)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Files != 4 || receipt.Bytes != inv.ColdBytes || receipt.ID == "" || receipt.Digest != inv.Digest || len(receipt.Parts) != 3 {
		t.Fatal(receipt)
	}
	for i, p := range receipt.Parts {
		encrypted := read(t, p.Path)
		digest := sha256.Sum256(encrypted)
		if bytes.Contains(encrypted, []byte("PRIVATE-CONTENTS")) || bytes.Contains(encrypted, []byte("年报")) ||
			bytes.Contains(encrypted, password) || bytes.Contains(encrypted, []byte(src[0])) || p.Number != i+1 || p.Bytes != int64(len(encrypted)) || p.SHA256 != hex.EncodeToString(digest[:]) {
			t.Fatal("invalid encrypted stripe", p)
		}
	}
	if !bytes.Equal(data, read(t, original)) {
		t.Fatal("original changed")
	}
	slices.Reverse(outputs)
	dst := filepath.Join(filepath.Dir(src[0]), "restored")
	got, err := Restore(t.Context(), outputs, password, dst)
	if err != nil || got.ID != receipt.ID || !slices.Equal(got.Parts, receipt.Parts) {
		t.Fatal(got, err)
	}
	if !bytes.Equal(read(t, filepath.Join(dst, "source-001", "reports/年报.xlsx")), data) ||
		string(read(t, filepath.Join(dst, "source-002", "reports/年报.xlsx"))) != "other root" || len(read(t, filepath.Join(dst, "source-002", "empty"))) != 0 {
		t.Fatal("wrong restored files")
	}
	for _, name := range []string{".restore-incomplete", "source-001/hot.pdf"} {
		if _, e := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(e) {
			t.Fatal("unexpected restore output", name)
		}
	}
	if _, e := Archive(t.Context(), inv, outputs, password); e == nil {
		t.Fatal("accepted existing output")
	}
	if _, e := Verify(t.Context(), outputs[:2], password); e == nil {
		t.Fatal("missing a fragment")
	}
	if _, e := Verify(t.Context(), []string{outputs[0], outputs[1], outputs[1]}, password); e == nil {
		t.Fatal("duplicate fragment")
	}
	if _, e := Verify(t.Context(), outputs, []byte("wrong-password")); e == nil {
		t.Fatal("wrong key authenticated")
	}
	shard := receipt.Parts[1].Path
	damaged := read(t, shard)
	damaged[len(damaged)/2] ^= 1
	if err = os.WriteFile(shard, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Restore(t.Context(), outputs, password, dst+"-corrupt"); err == nil {
		t.Fatal("accepted corrupt data")
	}
	if _, e := os.Stat(dst + "-corrupt"); !os.IsNotExist(e) {
		t.Fatal("created output before verifying")
	}
	damaged[len(damaged)/2] ^= 1
	if err = os.WriteFile(shard, append(damaged, 0), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = Verify(t.Context(), outputs, password); err == nil {
		t.Fatal("accepted trailing bytes")
	}
}

func TestRejectUnapprovedTransfers(t *testing.T) {
	src, out := testDirs(t)
	p := sample(t, src[0], "file.bin", []byte("old"), true)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	pass := []byte("synthetic-test-password")
	for _, targets := range [][]string{out[:2], {out[0], out[0], out[1]}, {out[0], out[1], filepath.Join(src[0], "nested")}, {out[0], out[1], src[1]}} {
		if _, e := PrepareOutputs(inv, targets); e == nil {
			t.Fatal("accepted invalid outputs", targets)
		}
	}
	if _, err = PrepareOutputs(inv, out); err != nil {
		t.Fatal(err)
	}
	alternate := slices.Clone(out)
	slices.Reverse(alternate)
	if _, err = Archive(t.Context(), inv, alternate, pass); !errors.Is(err, errChanged) {
		t.Fatal("unapproved destination order", err)
	}
	c, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = Archive(c, inv, out, pass); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = Archive(t.Context(), inv, out, []byte("123")); err == nil {
		t.Fatal("short password")
	}
	inv.Cold[0].Path = "../foo"
	if _, err = Archive(t.Context(), inv, out, pass); !errors.Is(err, errChanged) {
		t.Fatal("modified manifest", err)
	}
	inv.Cold[0].Path = "file.bin"
	if err = os.Rename(p, p+".backup"); err != nil {
		t.Fatal(err)
	}
	replacement := sample(t, src[0], "file.bin", []byte("new"), true)
	if err = os.Chtimes(replacement, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(p+".backup", filepath.Join(filepath.Dir(src[0]), "backup")); err != nil {
		t.Fatal(err)
	}
	if _, err = Archive(t.Context(), inv, out, pass); !errors.Is(err, errChanged) {
		t.Fatal("file replaced", err)
	}
	for _, o := range out {
		if _, err = os.Lstat(o); !os.IsNotExist(err) {
			t.Fatal("created unapproved output", o)
		}
	}
}

func TestArchivePathRules(t *testing.T) {
	for _, name := range []string{"..", "../outside", "C:/file", "file:fork", `dir\foo`, "/abs", "dir/./foo", "dir/..", "./file", "foo/", "name.", "empty ", "\x00", strings.Repeat("a", maxName+1)} {
		if portable(name) {
			t.Fatalf("unsafe path %q", name)
		}
	}
	if !portable("dir/年报.xlsx") {
		t.Fatal("valid path rejected")
	}
}

func TestApprovalBindsTargetParentAndContent(t *testing.T) {
	src, out := testDirs(t)
	sample(t, src[0], "approved", []byte("reviewed"), true)
	password := []byte("synthetic-test-password")
	parent := filepath.Join(filepath.Dir(src[0]), "parent")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	out[0] = filepath.Join(parent, "target")
	inv, err := Analyze(t.Context(), src, 30)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = PrepareOutputs(inv, out); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(parent, parent+"-original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = Archive(t.Context(), inv, out, password); !errors.Is(err, errChanged) {
		t.Fatal("replacement parent", err)
	}
	if _, err = os.Stat(out[0]); !os.IsNotExist(err) {
		t.Fatal("output in unapproved parent")
	}
	if _, err = PrepareOutputs(inv, out); err != nil {
		t.Fatal(err)
	}
	// Simulate a filesystem with metadata frozen at review time but different
	// contents during streaming. The declared hash still has to match the bytes.
	inv.Cold[0].SHA256 = strings.Repeat("0", 64)
	inv.Digest = inv.digest()
	if _, err = Archive(t.Context(), inv, out, password); !errors.Is(err, errChanged) {
		t.Fatal("content hash mismatch", err)
	}
	var interrupted *ArchiveError
	if !errors.As(err, &interrupted) || interrupted.Stage != ArchiveWrite ||
		len(interrupted.CreatedParts) != 3 || !strings.Contains(err.Error(), "三个新目录") {
		t.Fatal("missing incomplete write details", err)
	}
	if _, err = Verify(t.Context(), out, password); err == nil {
		t.Fatal("partial ciphertext was accepted")
	}
}

// Observe the files at cancellation checkpoints without timing assumptions.
type checkpointContext struct {
	context.Context
	check func()
}

func (c checkpointContext) Err() error {
	c.check()
	return c.Context.Err()
}

func TestArchiveReportsOnlyOwnOutputs(t *testing.T) {
	src, out := testDirs(t)
	sample(t, src[0], "cold", []byte("archive"), true)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := PrepareOutputs(inv, out)
	if err != nil {
		t.Fatal(err)
	}
	// Another process takes the second path after preflight. Its file must
	// never be recorded as an output of this job, replaced or removed.
	first := filepath.Join(dirs[0], partFile)
	var other string
	ctx := checkpointContext{t.Context(), func() {
		if _, statErr := os.Stat(first); statErr == nil && other == "" {
			other = sample(t, dirs[1], partFile, []byte("unrelated"), false)
		}
	}}
	receipt, err := Archive(ctx, inv, dirs, []byte("synthetic-test-password"))
	var interrupted *ArchiveError
	if receipt != nil || !errors.Is(err, os.ErrExist) || !errors.As(err, &interrupted) ||
		interrupted.Stage != ArchiveCreate || !slices.Equal(interrupted.CreatedDirs, dirs[:1]) ||
		!slices.Equal(interrupted.CreatedParts, []string{first}) {
		t.Fatal("wrong creation error", receipt, err)
	}
	if string(read(t, other)) != "unrelated" {
		t.Fatal("other file changed")
	}
	if _, err = os.Stat(first); err != nil {
		t.Fatal("first part was removed", err)
	}
	if _, err = os.Stat(dirs[2]); !os.IsNotExist(err) {
		t.Fatal("unexpected third output", err)
	}
}

func TestArchiveCancellation(t *testing.T) {
	// A multi-frame file writes to disk before its final frame. A tiny file
	// fits in the buffers until finish, so the first checkpoint after a
	// non-empty third part will be in Verify instead.
	t.Run("mid-write", func(t *testing.T) { testCancelAfterFlush(t, chunkSize+1, ArchiveWrite) })
	t.Run("before-verification", func(t *testing.T) { testCancelAfterFlush(t, 7, ArchiveVerify) })
}

func testCancelAfterFlush(t *testing.T, size int, stage string) {
	t.Helper()
	src, out := testDirs(t)
	data := bytes.Repeat([]byte("a"), size)
	original := sample(t, src[0], "cold", data, true)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	dirs, err := PrepareOutputs(inv, out)
	if err != nil {
		t.Fatal(err)
	}
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := checkpointContext{base, func() {
		if st, statErr := os.Stat(filepath.Join(dirs[2], partFile)); statErr == nil && st.Size() > 0 {
			cancel()
		}
	}}
	password := []byte("synthetic-test-password")
	receipt, err := Archive(ctx, inv, dirs, password)
	var interrupted *ArchiveError
	if receipt != nil || !errors.Is(err, context.Canceled) || !errors.As(err, &interrupted) ||
		interrupted.Stage != stage || !slices.Equal(interrupted.CreatedDirs, dirs) ||
		len(interrupted.CreatedParts) != 3 || strings.Contains(err.Error(), string(password)) ||
		!bytes.Equal(read(t, original), data) {
		t.Fatal("wrong cancellation details", receipt, err)
	}
	if strings.Contains(err.Error(), "wish verify") != (stage == ArchiveVerify) {
		t.Fatal("verification advice inappropriate for current stage", err)
	}
	verified, err := Verify(t.Context(), interrupted.CreatedDirs, password)
	if stage == ArchiveWrite {
		if !errors.Is(err, errCorrupt) || verified != nil {
			t.Fatal("partial write accepted", verified, err)
		}
		return
	}
	if err != nil || verified.Digest != inv.Digest {
		t.Fatal(verified, err)
	}
	for i, part := range verified.Parts {
		if part.Path != interrupted.CreatedParts[i] {
			t.Fatal("wrong pending part", part.Path)
		}
	}
}
