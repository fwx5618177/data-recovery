package recovery

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"data-recovery/internal/types"
)

// Preserves a real exFAT directory entry and allocation geometry, including
// a deleted entry whose entire data extent has already been overwritten.
func photoVolume(name string, body []byte) []byte {
	img := deletedExfatImage()
	le := binary.LittleEndian
	img[109] = 6
	le.PutUint32(img[92:], 127)
	root := img[(32+3*64)*512:]
	copy(root[:96], img[35*512:35*512+96])
	le.PutUint64(root[40:], uint64(len(body)))
	le.PutUint64(root[56:], uint64(len(body)))
	for i, c := range []byte(name) {
		root[66+2*i] = c
	}
	copy(img[(32+4*64)*512:], body)
	return img
}

func testPhoto(t *testing.T, n int, asPNG bool) []byte {
	t.Helper()
	noise := image.NewRGBA(image.Rect(0, 0, n, n))
	rng := rand.NewPCG(1, 42)
	for i := 0; i < len(noise.Pix); i += 4 {
		binary.LittleEndian.PutUint32(noise.Pix[i:], uint32(rng.Uint64())|0xff000000)
	}
	var b bytes.Buffer
	if asPNG {
		checkReview(t, png.Encode(&b, noise))
	} else {
		checkReview(t, jpeg.Encode(&b, noise, nil))
	}
	return b.Bytes()
}

func TestDeletedImageOutput(t *testing.T) {
	whole := testPhoto(t, 240, false)
	start := bytes.Index(whole, []byte{255, 196})
	end := start + 2 + int(binary.BigEndian.Uint16(whole[start+2:]))
	missing := append(bytes.Clone(whole[:start]), whole[end:]...)
	for _, tc := range []struct {
		name  string
		body  []byte
		mode  types.ScanMode
		valid bool
	}{
		{"valid", whole, types.ScanQuick, true}, {"zeros", make([]byte, len(whole)), types.ScanQuick, false},
		{"missing-dht", missing, types.ScanQuick, false}, {"truncated", whole[:len(whole)/2], types.ScanQuick, false},
		{"carved", missing, types.ScanDeep, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine()
			defer e.Shutdown()
			res, err := e.Scan(reviewImage(t, photoVolume("PIC.JPG", tc.body)), tc.mode, ScanCallbacks{})
			checkReview(t, err)
			if len(res.Files) != 1 {
				t.Fatalf("found %d", len(res.Files))
			}
			f := res.Files[0]
			if tc.name == "missing-dht" {
				thumb, err := e.PreviewImage(f.ID)
				checkReview(t, err)
				if thumb.Method != "dht-injection" || thumb.Embedded {
					t.Fatal("repair preview missing")
				}
			}
			r, err := e.Recover([]string{f.ID}, t.TempDir(), RecoverCallbacks{})
			checkReview(t, err)
			rec := r.Records[0]
			if (rec.State == RecoveryStateSuccess) != tc.valid || rec.OutputPath == "" {
				t.Fatalf("incorrect outcome: %+v", rec)
			}
			out, err := os.ReadFile(rec.OutputPath)
			checkReview(t, err)
			if rec.Image == nil || rec.SHA256 != fmt.Sprintf("%x", sha256.Sum256(tc.body)) {
				t.Fatalf("missing integrity record: %+v", rec)
			}
			if tc.name == "zeros" && (rec.Image.Status != "damaged" || rec.Image.CopyPath != "") {
				t.Fatal(rec.Image)
			}
			if !tc.valid && tc.name != "zeros" {
				copyData, err := os.ReadFile(rec.Image.CopyPath)
				checkReview(t, err)
				if rec.Image.Status != "repaired" || rec.Image.CopySHA256 != fmt.Sprintf("%x", sha256.Sum256(copyData)) || rec.Image.CopyBytes != int64(len(copyData)) {
					t.Fatal(rec.Image)
				}
				if _, err = jpeg.Decode(bytes.NewReader(copyData)); err != nil {
					t.Fatal(err)
				}
				if tc.name != "truncated" && rec.Image.Method != "dht-injection" {
					t.Fatal(rec.Image)
				}
				path, err := ExportReportCSV(r.Records, t.TempDir())
				checkReview(t, err)
				report, err := os.ReadFile(path)
				checkReview(t, err)
				rows, err := csv.NewReader(bytes.NewReader(report)).ReadAll()
				checkReview(t, err)
				if len(rows) != 2 || !strings.Contains(strings.Join(rows[1], ","), rec.Image.CopySHA256) {
					t.Fatal(rows)
				}
			}
			if !bytes.Equal(out, tc.body) {
				t.Fatal("original bytes changed")
			}
		})
	}
}

func TestLargePhotoPreview(t *testing.T) {
	body := testPhoto(t, 1024, true)
	if len(body) <= 2<<20 {
		t.Fatal("fixture too small")
	}
	e := NewEngine()
	defer e.Shutdown()
	res, err := e.Scan(reviewImage(t, photoVolume("PIC.PNG", body)), types.ScanQuick, ScanCallbacks{})
	checkReview(t, err)
	if len(res.Files) != 1 {
		t.Fatal(len(res.Files))
	}
	preview, err := e.PreviewImage(res.Files[0].ID)
	checkReview(t, err)
	img, err := jpeg.Decode(bytes.NewReader(preview.JPEG))
	checkReview(t, err)
	if preview.Embedded || img.Bounds().Dx() != 1024 {
		t.Fatal(img.Bounds())
	}
}

func TestPhotoFragmentReassembly(t *testing.T) {
	original := testPhoto(t, 240, true)
	first := bytes.Index(original, []byte("IDAT")) - 4
	second := first + 12 + int(binary.BigEndian.Uint32(original[first:]))
	pngGap := append(bytes.Clone(original[:second]), make([]byte, 512)...)
	pngGap = append(pngGap, original[second:]...)

	// Two constant gray blocks with a restart interval of one. Each block
	// is a zero DC difference followed by EOB and padding (00101011).
	var buf bytes.Buffer
	gray := image.NewGray(image.Rect(0, 0, 16, 8))
	for i := range gray.Pix {
		gray.Pix[i] = 128
	}
	checkReview(t, jpeg.Encode(&buf, gray, nil))
	src := buf.Bytes()
	sos := bytes.Index(src, []byte{255, 218})
	head := append(bytes.Clone(src[:sos]), 255, 221, 0, 4, 0, 1)
	head = append(head, src[sos:sos+2+int(binary.BigEndian.Uint16(src[sos+2:]))]...)
	head = append(head, 0x2b)
	rest := []byte{255, 208, 0x2b, 255, 217}
	intact := append(bytes.Clone(head), rest...)
	_, err := jpeg.Decode(bytes.NewReader(intact))
	checkReview(t, err)
	gap := append(bytes.Clone(head), 255, 216, 0, 0, 0, 0)
	gap = append(gap, rest...)
	for _, tc := range []struct {
		method, file          string
		broken, prefix, whole []byte
	}{
		{"png-chunks", "PIC.PNG", pngGap, original[:second], original},
		{"jpeg-rst", "PIC.JPG", gap, head, intact},
	} {
		t.Run(tc.method, func(t *testing.T) {
			e := NewEngine()
			defer e.Shutdown()
			res, err := e.Scan(reviewImage(t, photoVolume(tc.file, tc.broken)), types.ScanDeep, ScanCallbacks{})
			checkReview(t, err)
			if len(res.Files) != 1 {
				t.Fatalf("fragment candidates: %d", len(res.Files))
			}
			r, err := e.Recover([]string{res.Files[0].ID}, t.TempDir(), RecoverCallbacks{})
			checkReview(t, err)
			rec := r.Records[0]
			if rec.State != RecoveryStatePartial || rec.Image == nil || rec.Image.Method != tc.method {
				t.Fatalf("record %+v image %+v", rec, rec.Image)
			}
			for path, want := range map[string][]byte{rec.OutputPath: tc.prefix, rec.Image.CopyPath: tc.whole} {
				got, err := os.ReadFile(path)
				checkReview(t, err)
				if !bytes.Equal(got, want) {
					t.Fatalf("%s got %d expected %d", path, len(got), len(want))
				}
			}
		})
	}
}

func TestExFATInitializedLength(t *testing.T) {
	img := deletedExfatImage()
	binary.LittleEndian.PutUint64(img[35*512+40:], 2)
	e := NewEngine()
	defer e.Shutdown()
	res, err := e.Scan(reviewImage(t, img), types.ScanQuick, ScanCallbacks{})
	checkReview(t, err)
	if len(res.Files) != 1 {
		t.Fatal(len(res.Files))
	}
	b, err := e.ReadFilePreview(res.Files[0].ID, 4)
	checkReview(t, err)
	if !bytes.Equal(b, []byte{'t', 'e', 0, 0}) {
		t.Fatalf("uninitialized data exposed: %x", b)
	}
}

func TestFragmentedFATImage(t *testing.T) {
	data := testPhoto(t, 8, false)
	if len(data) <= 512 || len(data) > 1024 {
		t.Fatal(len(data))
	}
	volume, _ := fragmentedFATImage()
	copy(volume[81*512:], "PHOTO   JPG")
	binary.LittleEndian.PutUint32(volume[81*512+28:], uint32(len(data)))
	copy(volume[113*512:], data[:512])
	copy(volume[115*512:], data[512:])
	e := NewEngine()
	defer e.Shutdown()
	res, err := e.Scan(reviewImage(t, volume), types.ScanQuick, ScanCallbacks{})
	checkReview(t, err)
	if len(res.Files) != 1 {
		t.Fatal(len(res.Files))
	}
	id := res.Files[0].ID
	_, err = e.PreviewImage(id)
	checkReview(t, err)
	report, err := e.Recover([]string{id}, t.TempDir(), RecoverCallbacks{})
	checkReview(t, err)
	r := report.Records[0]
	if r.State != RecoveryStateSuccess || r.Image == nil || r.Image.Status != "decoded" || r.SHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) {
		t.Fatalf("%+v", r)
	}
}

func TestExFATRefusesReallocatedPhoto(t *testing.T) {
	volume := photoVolume("PIC.JPG", testPhoto(t, 8, false))
	root := volume[(32+3*64)*512:]
	copy(root[32:128], root[:96])
	clear(root[:32])
	root[0] = 0x81
	binary.LittleEndian.PutUint32(root[20:], 2)
	binary.LittleEndian.PutUint64(root[24:], 16)
	volume[32*512] = 1 << 4 // cluster 6 has been reassigned
	e := NewEngine()
	defer e.Shutdown()
	r, err := e.Scan(reviewImage(t, volume), types.ScanQuick, ScanCallbacks{})
	checkReview(t, err)
	if len(r.Files) != 1 {
		t.Fatal(len(r.Files))
	}
	if _, err := e.PreviewImage(r.Files[0].ID); err == nil {
		t.Fatal("preview exposed a reallocated cluster")
	}
	result, err := e.Recover([]string{r.Files[0].ID}, t.TempDir(), RecoverCallbacks{})
	checkReview(t, err)
	if rec := result.Records[0]; rec.OutputPath != "" || rec.State == RecoveryStateSuccess {
		t.Fatal(rec)
	}
}

// Each iteration includes a fresh scan, export, readback and independent
// decode. Report results against the pre-damage original, never the damaged input.
func BenchmarkPhotoRecovery(b *testing.B) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 1024, 768)), nil); err != nil {
		b.Fatal(err)
	}
	whole := buf.Bytes()
	digest := sha256.Sum256(whole)
	for _, tc := range []struct {
		name string
		data []byte
		mode types.ScanMode
	}{
		{"deleted", whole, types.ScanQuick},
		{"directory-lost", whole, types.ScanDeep},
		{"missing-eoi", whole[:len(whole)-2], types.ScanQuick},
		{"overwritten", make([]byte, len(whole)), types.ScanQuick},
	} {
		b.Run(tc.name, func(b *testing.B) {
			dir := b.TempDir()
			src := filepath.Join(dir, "usb.img")
			img := photoVolume("PIC.JPG", tc.data)
			if tc.mode == types.ScanDeep {
				clear(img[:(32+4*64)*512])
			}
			if err := os.WriteFile(src, img, 0600); err != nil {
				b.Fatal(err)
			}
			found, exact, opened, falsePass, preserved := 0, 0, 0, 0, 0
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				e := NewEngine()
				res, err := e.Scan(src, tc.mode, ScanCallbacks{})
				if err != nil {
					b.Fatal(err)
				}
				if len(res.Files) != 1 {
					e.Shutdown()
					continue
				}
				found++
				r, err := e.Recover([]string{res.Files[0].ID}, filepath.Join(dir, fmt.Sprint(i)), RecoverCallbacks{})
				e.Shutdown()
				if err != nil {
					b.Fatal(err)
				}
				rec := r.Records[0]
				raw, err := os.ReadFile(rec.OutputPath)
				if err != nil {
					b.Fatal(err)
				}
				if bytes.Equal(raw, tc.data) {
					preserved++
				}
				if sha256.Sum256(raw) == digest {
					exact++
				} else if rec.State == RecoveryStateSuccess {
					falsePass++
				}
				if rec.Image != nil && rec.Image.CopyPath != "" {
					raw, err = os.ReadFile(rec.Image.CopyPath)
					if err != nil {
						b.Fatal(err)
					}
				}
				if _, err := jpeg.Decode(bytes.NewReader(raw)); err == nil {
					opened++
				}
			}
			b.StopTimer()
			for name, n := range map[string]int{"found": found, "original-sha": exact, "openable": opened, "false-success": falsePass, "input-preserved": preserved} {
				b.ReportMetric(100*float64(n)/float64(b.N), name+"-%")
			}
		})
	}
}

func TestFATRejectsLaterLiveOwner(t *testing.T) {
	img, _ := fragmentedFATImage()
	root := img[81*512:]
	copy(root[32:64], root[:32])
	root[0] = 0xe5
	e := NewEngine()
	defer e.Shutdown()
	r, err := e.Scan(reviewImage(t, img), types.ScanQuick, ScanCallbacks{})
	checkReview(t, err)
	if len(r.Files) != 2 {
		t.Fatal(len(r.Files))
	}
	for _, f := range r.Files {
		_, err := e.ReadFilePreview(f.ID, 512)
		if f.IsDeleted != (err != nil) {
			t.Fatal(f.FileName, err)
		}
	}
}

func TestMultiGapPhotos(t *testing.T) {
	whole := testPhoto(t, 320, true)
	var broken []byte
	gaps := 0
	for pos := 8; pos < len(whole); {
		if pos == 8 {
			broken = append(broken, whole[:8]...)
		}
		end := pos + int(binary.BigEndian.Uint32(whole[pos:])) + 12
		broken = append(broken, whole[pos:end]...)
		if string(whole[pos+4:pos+8]) == "IDAT" && gaps < 3 {
			broken = append(broken, make([]byte, 1024)...)
			gaps++
		}
		pos = end
	}
	if gaps != 3 {
		t.Fatal("not enough chunks")
	}
	c := imageCandidate(t.Context(), broken, "png")
	if !bytes.Equal(c.data, whole) {
		t.Fatal("PNG three-gap repair failed")
	}
}

func TestMultiGapJPEG(t *testing.T) {
	var b bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 32, 8))
	for i := range img.Pix {
		img.Pix[i] = 128
	}
	checkReview(t, jpeg.Encode(&b, img, nil))
	src := b.Bytes()
	sos := bytes.Index(src, []byte{255, 218})
	head := append(bytes.Clone(src[:sos]), 255, 221, 0, 4, 0, 1)
	head = append(head, src[sos:sos+2+int(binary.BigEndian.Uint16(src[sos+2:]))]...)
	good, bad := bytes.Clone(head), bytes.Clone(head)
	for i := byte(0); i < 3; i++ {
		good = append(good, 0x2b, 255, 208+i)
		bad = append(bad, 0x2b, 255, 216, 0, 0, 0, 255, 208+i)
	}
	good = append(good, 0x2b, 255, 217)
	bad = append(bad, 0x2b, 255, 217)
	_, err := jpeg.Decode(bytes.NewReader(good))
	checkReview(t, err)
	c := imageCandidate(t.Context(), bad, "jpg")
	if c.method != "jpeg-rst" || !bytes.Equal(c.data, good) {
		t.Fatalf("JPEG three-gap repair failed: %s", c.method)
	}
}
