package targetrecovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/types"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Build two deleted FAT16 files with the same name and distinct contents,
// a live namesake, a file born in another year and one lacking creation time.
func fatFixture(t *testing.T) (source, report string) {
	t.Helper()
	const sector = 512
	img := make([]byte, 10000*sector)
	le := binary.LittleEndian
	le.PutUint16(img[11:], sector)
	img[13], img[16] = 1, 2
	le.PutUint16(img[14:], 1)
	le.PutUint16(img[17:], 512)
	le.PutUint16(img[19:], 10000)
	le.PutUint16(img[22:], 40)
	le.PutUint16(img[510:], 0xaa55)
	for i, year := range []uint16{2025, 2025, 2025, 2023, 0} {
		cluster := uint16(2 + i)
		for _, off := range []int{1, 41} {
			le.PutUint16(img[off*sector+int(cluster)*2:], 0xffff)
		}
		root := img[81*sector+i*32:]
		copy(root, "AREPORT TXT")
		if i != 2 {
			root[0] = 0xe5
		}
		root[11] = 0x20
		if year > 0 {
			le.PutUint16(root[16:], (year-1980)<<9|6<<5|15)
		}
		le.PutUint16(root[24:], (2025-1980)<<9|12<<5|10)
		le.PutUint16(root[26:], cluster)
		le.PutUint32(root[28:], sector)
		copy(img[(113+i)*sector:], bytes.Repeat([]byte{byte('A' + i)}, sector))
	}
	dir := t.TempDir()
	source = filepath.Join(dir, "synthetic.img")
	report = filepath.Join(dir, "report.json")
	must(t, os.WriteFile(source, img, 0600))
	return
}

func TestReviewExplicitFATRecovery(t *testing.T) {
	source, report := fatFixture(t)
	q := Query{Keywords: []string{"报表", "ＲＥＰＯＲＴ"}, Extensions: []string{".TXT", "txt"}, DeletedOnly: true, CreatedYear: 2025}
	r, err := Scan(t.Context(), source, report, q)
	must(t, err)
	if len(r.Matches) != 2 || len(r.Alternatives) != 1 || r.Matches[0].Name != r.Matches[1].Name || r.Matches[0].ID == r.Matches[1].ID || r.Alternatives[0].CreatedTime != nil {
		t.Fatalf("unexpected candidates %+v", r)
	}
	if len(r.Query.Extensions) != 1 || r.Query.Extensions[0] != "txt" {
		t.Fatal(r.Query)
	}
	must(t, os.Rename(source, source+".off"))
	offline, err := Find(t.Context(), report, q)
	must(t, err)
	if offline.Digest != r.Digest || !offline.ValidDigest() {
		t.Fatal("offline review changed")
	}
	offline.Matches[0].Name = "tampered preview"
	if offline.ValidDigest() {
		t.Fatal("accepted a modified preview")
	}
	must(t, os.Rename(source+".off", source))
	dir := filepath.Join(filepath.Dir(source), "recovered")
	id := r.Matches[1].ID
	for _, ids := range [][]string{nil, {id, id}, {"*"}, {"unknown"}} {
		if _, e := Recover(t.Context(), report, q, source, r.Digest, ids, dir); e == nil {
			t.Fatalf("accepted %v", ids)
		}
	}
	selected := []string{id}
	if _, e := Recover(t.Context(), report, q, source, "changed", selected, dir); e == nil {
		t.Fatal("accepted wrong digest")
	}
	if _, e := Recover(t.Context(), report, q, report, r.Digest, selected, dir); e == nil {
		t.Fatal("accepted wrong source")
	}
	if _, e := Recover(t.Context(), report, Query{CreatedYear: 2025}, source, r.Digest, selected, dir); e == nil {
		t.Fatal("accepted changed conditions")
	}
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatalf("unexpected output before approval: %v", e)
	}
	out, err := Recover(t.Context(), report, r.Query, source, r.Digest, selected, dir)
	must(t, err)
	if out.Summary.Succeeded != 1 || out.Summary.Total != 1 || out.Summary.Records[0].FileID != id || out.Manifest != filepath.Join(dir, "manifest.json") {
		t.Fatal(out)
	}
	if !strings.HasPrefix(out.Summary.Records[0].OutputPath, filepath.Join(dir, "fat")+string(filepath.Separator)) {
		t.Fatal("output mislabeled", out.Summary.Records[0].OutputPath)
	}
	payload, err := os.ReadFile(out.Summary.Records[0].OutputPath)
	must(t, err)
	letter := byte('B')
	if strings.HasSuffix(id, "_2") {
		letter = 'A'
	}
	if !bytes.Equal(payload, bytes.Repeat([]byte{letter}, 512)) {
		t.Fatalf("wrong file: %q", id)
	}
	for _, path := range []string{out.Selection, out.Manifest} {
		b, e := os.ReadFile(path)
		must(t, e)
		if !json.Valid(b) || !bytes.Contains(b, []byte(id)) || bytes.Contains(b, []byte(r.Matches[0].ID)) {
			t.Fatal(path)
		}
	}
	if _, e := Recover(t.Context(), report, q, source, r.Digest, selected, dir); e == nil {
		t.Fatal("accepted existing directory")
	}
}

func TestDriftAndCancellation(t *testing.T) {
	source, report := fatFixture(t)
	q := Query{Keywords: []string{"report"}, DeletedOnly: true}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Scan(ctx, source, report, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, e := Scan(t.Context(), source, report, Query{Keywords: []string{"*"}}); e == nil {
		t.Fatal("accepted wildcard")
	}
	r, err := Scan(t.Context(), source, report, q)
	must(t, err)
	if _, e := Scan(t.Context(), source, report, q); e == nil {
		t.Fatal("overwrote report")
	}
	ids := []string{r.Matches[0].ID}
	dest := filepath.Join(filepath.Dir(source), "new-output")
	// Same item IDs but a changed review document must need new confirmation.
	b, err := os.ReadFile(report)
	must(t, err)
	must(t, os.WriteFile(report, append(b, ' '), 0600))
	if _, e := Recover(t.Context(), report, q, source, r.Digest, ids, dest); e == nil {
		t.Fatal("ignored changed report")
	}
	must(t, os.WriteFile(report, b, 0600))
	must(t, os.WriteFile(source, []byte("different"), 0600))
	if _, e := Recover(t.Context(), report, q, source, r.Digest, ids, dest); e == nil {
		t.Fatal("ignored changed source")
	}
	if _, e := os.Stat(dest); !os.IsNotExist(e) {
		t.Fatalf("created output on failure: %v", e)
	}
}

func TestCreationMetadataAndDeletedHints(t *testing.T) {
	created := time.Date(2025, 12, 31, 23, 0, 0, 0, time.FixedZone("local", 8*3600))
	modified := created.AddDate(1, 0, 0)
	makeFile := func(id, source string) *types.RecoveredFile {
		return &types.RecoveredFile{ID: id, Source: source, FileName: "2024年报.XLSX", Size: 128, Extension: "XLSX", CreatedTime: &created, ModifiedTime: &modified, IsDeleted: true}
	}
	exact := makeFile("known", "ntfs")
	noDate := makeFile("no-date", "ntfs")
	noDate.CreatedTime = nil
	noDate.ModifiedTime = &created
	live := makeFile("live", "ntfs")
	live.IsDeleted = false
	different := makeFile("old", "ntfs")
	different.CreatedTime = &modified
	hint := makeFile("usn", "ntfs-usn-hint")
	hint.Size = 0
	raw := makeFile("carve_0", "carver")
	legacy := makeFile("legacy", "ext")
	dir := t.TempDir()
	path := filepath.Join(dir, "scan.json")
	report := Report{ScanResult: &types.ScanResult{Files: []*types.RecoveredFile{exact, noDate, live, different, hint, raw, legacy}, SkippedBytes: 123}, SourceFingerprint: strings.Repeat("a", 64), Completed: true, Mode: "full", DrivePath: filepath.Join(dir, "missing.img")}
	b, err := json.Marshal(report)
	must(t, err)
	must(t, os.WriteFile(path, b, 0600))
	q := Query{Keywords: []string{"年报"}, Extensions: []string{"xlsx"}, CreatedYear: 2025, DeletedOnly: true}
	r, err := Find(t.Context(), path, q)
	must(t, err)
	if r.MatchCount != 1 || r.Matches[0].ID != "known" || r.AlternativeCount != 3 || r.HintCount != 1 || r.SkippedBytes != 123 {
		t.Fatalf("bad review %+v", r)
	}
	if c := r.Alternatives[2]; c.ID != "carve_0" || c.IsDeleted != nil || c.CreatedTime != nil {
		t.Fatalf("misleading metadata: %+v", c)
	}
	if r.Alternatives[1].CreatedTime != nil {
		t.Fatal("legacy ext ctime used as birth")
	}
	report.Files = nil
	for i := range maxPerGroup + 1 {
		report.Files = append(report.Files, makeFile(fmt.Sprint(i), "ntfs"))
	}
	second := filepath.Join(dir, "new.json")
	must(t, WriteReport(second, report))
	r, err = Find(t.Context(), second, q)
	must(t, err)
	if r.MatchCount != maxPerGroup+1 || len(r.Matches) != maxPerGroup {
		t.Fatal(r.MatchCount)
	}
	for _, bad := range []Query{{}, {CreatedYear: 1500}, {Extensions: []string{"*.xlsx"}}, {Keywords: []string{" "}}} {
		if _, err = Find(t.Context(), path, bad); err == nil {
			t.Fatalf("accepted invalid query %+v", bad)
		}
	}
}

func TestWindowsRecoveryDeviceNames(t *testing.T) {
	for _, s := range []string{`\\.\D:`, `\\.\PhysicalDrive12`, `\\?\Volume{00000000-0000-0000-0000-000000000000}`} {
		if !windowsDisk.MatchString(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{`D:`, `\\.\D:\`, `\\.\D:\folder`, `\\.\pipe\log`, `\\.\PhysicalDrive1\folder`, `\\?\GLOBALROOT\Device\Example`} {
		if windowsDisk.MatchString(s) {
			t.Fatal(s)
		}
	}
	if _, err := sourcePath("D:"); err == nil {
		t.Fatal("accepted bare drive letter")
	}
}
