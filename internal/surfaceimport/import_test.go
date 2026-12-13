package surfaceimport

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"

	"golang.org/x/text/encoding/unicode"
)

const exampleHD = "HD Tune Pro: DEMO-Drive Error Scan\r\nSerial number : DISK0001\r\nScanned data : 3999 GB\r\nDamaged Blocks : 0.0 %\r\nElapsed Time : 7:46:17\r\n"
const exampleVC = `15:31:00 : Starting Victoria 5.36 HDD/SSD
15:31:02 : Model: DEMO-Drive; Capacity: 90000 LBAs; SN: DISK0001; FW: A1
15:31:05 : Starting Reading, LBA=0..89999, FULL, sequential access, timeout 10000ms
15:31:06 : Warning! Block start at 2048 (1 MB) = 1570 ms
15:31:08 : Block start at 4096 Read error: preset timeout limit
15:31:15 : *** Scan results: Warnings - 1, errors - 1. Last block at 89990 (43 MB)
15:31:16 : Speed: Maximum 155 MB/s. Average 122.4 MB/s. Minimum 95 MB/s.
`

func TestReports(t *testing.T) {
	hd, err := Parse([]byte(exampleHD), "auto")
	if err != nil || hd.Model != "DEMO-Drive" || hd.Serial != "DISK0001" || hd.Elapsed != "7:46:17" || hd.Damaged == nil || *hd.Damaged != 0 || hd.Errors != nil || hd.Progress != nil || hd.Scanned != "3999 GB" {
		t.Fatalf("%+v %v", hd, err)
	}
	raw, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().Bytes([]byte(exampleVC))
	if err != nil {
		t.Fatal(err)
	}
	vc, err := Parse(raw, "auto")
	if err != nil || vc.Serial != hd.Serial || vc.Model != hd.Model || vc.Firmware != "A1" || *vc.Start != 0 || *vc.End != 89999 || *vc.Last != 89990 || *vc.CapacityLBA != 90000 || *vc.Errors != 1 || *vc.Warnings != 1 || *vc.Average != 122.4 || vc.LogErrors != 1 || vc.LogSlow != 1 {
		t.Fatalf("%+v %v", vc, err)
	}
	partial := Item{Data: vc}
	partial.compare(nil)
	if !strings.Contains(strings.Join(partial.Notes, " "), "尚未到达") {
		t.Fatal(partial)
	}
}

func TestCSV(t *testing.T) {
	for _, delim := range []string{",", ";", "\t"} {
		data := strings.ReplaceAll("LBA,Time (ms),Status,SN\n0,999,OK,A\n20,1000,OK,A\n30,,ERR,A\n", ",", delim)
		d, err := Parse([]byte(data), "victoria")
		if err != nil || d.Rows != 3 || d.Serial != "A" || d.LogErrors != 1 || d.LogSlow != 1 || d.Progress != nil || d.Errors != nil {
			t.Fatal(d, err)
		}
	}
	data := "\ufeff软件,序列号,读取错误,进度,起始LBA,终止LBA\nVictoria,S-001,0,100.0%,0,1023"
	d, err := Parse([]byte(data), "auto")
	if err != nil || *d.Errors != 0 || *d.Progress != 100 || d.Serial != "S-001" || d.Last != nil {
		t.Fatal(d, err)
	}
}

func TestSummaryJSON(t *testing.T) {
	d, err := Parse([]byte(`{"tool":"HD Tune","device":{"serial":"0001","model":"DEMO"},"summary":{"damaged_blocks_pct":0,"scanned_gb":3999,"elapsed":"7:46:17"}}`), "auto")
	if err != nil || d.Serial != "0001" || d.Damaged == nil || *d.Damaged != 0 || d.Scanned != "3999 GB" || d.Elapsed != "7:46:17" {
		t.Fatal(d, err)
	}
	vc, err := Parse([]byte(`{"tool":"Victoria","scan":{"lbaStart":0,"lbaEnd":7814037167,"current_lba":7812308992,"err":0,"progress":100.0}}`), "auto")
	if err != nil || *vc.End != 7814037167 || *vc.Last != 7812308992 {
		t.Fatal(vc, err)
	}
}

func TestRejectAmbiguous(t *testing.T) {
	for _, raw := range []string{
		exampleHD + "Serial number : other", exampleVC + "Starting Reading, LBA=0..15000", exampleVC + "SN: OTHER",
		"Victoria\nStarting Reading, LBA=0..12", "HD Tune\nDamaged Blocks: 0.0", "HD Tune\nDamaged Blocks: 101%",
		"LBA,Time(ms),Status\n0,10,UNKNOWN", "LBA,Time(ms)\n0,NaN", "LBA,Time(ms),Serial\n0,1,A\n12,2,B",
		`{"tool":"Victoria","errors":0,"serial":"A","serial":"A"}`,
		`{"tool":"Victoria","errors":0,"err":1}`,
		`{"tool":"Victoria","errors":-1}`, `{"tool":"Victoria","errors":1}{}`, `{"tool":"Victoria","errors":1.4}`, `{"tool":"Victoria","errors":0,"model":8}`,
		`{"tool":"Victoria","startLBA":20,"endLBA":12,"errors":0}`,
		"%PDF-1.4", "binary\x00", "not a report", "", "HD Tune\nVictoria\nErrors: 0",
	} {
		if _, err := Parse([]byte(raw), "auto"); err == nil {
			t.Error("accepted", raw)
		}
	}
	if _, err := Parse([]byte(exampleVC), "hdtune"); err == nil {
		t.Fatal("accepted incompatible tool")
	}
}

func native(t *testing.T, dir string) string {
	t.Helper()
	h := &disk.SmartHealth{Available: true, Healthy: true, Serial: "DISK0001", Model: "DEMO-Drive"}
	r := &surface.Result{Schema: surface.Schema, Source: "/dev/sdb", IsDevice: true, Started: time.Now(), Finished: time.Now(), ID: "NATIVE-TEST", Before: h, After: h, Size: 4096, Read: 4096, Planned: 4096, Sector: 512, Attempted: 4096, Blocks: 1, Bins: [5]int64{1}, Options: surface.Options{BlockBytes: 4096, Timeout: time.Second, MaxErrors: 1}, Status: "complete", Segments: []surface.Segment{{Offset: 0, ReadBytes: 4096}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "native.json")
	if err := surface.SaveJSON(p, r); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBatch(t *testing.T) {
	root := t.TempDir()
	opt := Options{Output: filepath.Join(root, "new"), Native: []string{native(t, root)}}
	fixtures := []string{exampleHD, exampleVC, `{"tool":"Victoria","errors":0,"serial":"other","model":"<script>evil()</script>"}`}
	for i, fixture := range fixtures {
		path := filepath.Join(root, fmt.Sprintf("%d.txt", i))
		if err := os.WriteFile(path, []byte(fixture), 0600); err != nil {
			t.Fatal(err)
		}
		opt.Files = append(opt.Files, path)
	}
	b, err := Run(t.Context(), opt)
	if err != nil || len(b.Items) != 3 || len(b.Items[0].Native) != 1 || len(b.Items[1].Native) != 0 || len(b.Items[2].Native) != 0 {
		t.Fatal(err, b)
	}
	for i, it := range b.Items {
		original, e := os.ReadFile(filepath.Join(it.Directory, "original.bin"))
		if e != nil || !bytes.Equal(original, []byte(fixtures[i])) || it.SHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
			t.Fatal(it, e)
		}
		if _, e := surface.Load(filepath.Join(it.Directory, "external.json")); e == nil {
			t.Fatal("trusted imported report as native")
		}
	}
	html, e := os.ReadFile(filepath.Join(b.Output, "summary.html"))
	if e != nil || bytes.Contains(html, []byte("<script>")) || !bytes.Contains(html, []byte("<b>0%</b>")) || !bytes.Contains(html, []byte("NATIVE-TEST")) {
		t.Fatal(e, string(html))
	}
	if _, err := Run(t.Context(), opt); err == nil {
		t.Fatal("overwrote previous evidence")
	}
	opt.Output += "2"
	opt.Files = append(opt.Files, filepath.Join(root, "missing"))
	b, err = Run(t.Context(), opt)
	if err == nil || b.Status != "failed" || len(b.Items) != 4 || b.Items[3].Error == "" {
		t.Fatal(b, err)
	}
}

func TestRejectSymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(native(t, root), filepath.Join(root, "link")); err != nil {
		t.Skip("无法创建测试链接")
	}
	if _, err := rawFile(filepath.Join(root, "link")); err == nil {
		t.Fatal("read symlink")
	}
}

func FuzzThirdParty(f *testing.F) {
	for _, seed := range []string{exampleVC, exampleHD, "tool,errors\nVictoria,0", `{"tool":"Victoria","errorCount":0}`} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, b []byte) { _, _ = Parse(b, "auto") })
}
