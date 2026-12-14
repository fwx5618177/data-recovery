package carver

import (
	"bytes"
	"sync/atomic"
	"testing"

	"data-recovery/internal/signature"
	"data-recovery/internal/testutil"
	"data-recovery/internal/types"
)

func usbFixture() []byte {
	img := make([]byte, 16<<20)
	for i := range 8 {
		copy(img[(i<<20)+256:], "%PDF-1.4\n1 0 obj\nendobj\n%%EOF\r\n")
	}
	copy(img[9<<20:], bytes.Repeat(buildMP3Frame(), 260))
	copy(img[10<<20:], bytes.Repeat(buildAACFrame(256), 240))
	copy(img[11<<20:], buildJPEGOfSize(256<<10))
	return img
}

func scanUSBFixture(t testing.TB, data []byte) (int64, int64, map[string]int) {
	t.Helper()
	var reads, readBytes atomic.Int64
	base := testutil.NewMemReader(data)
	reader := scanReader{base, func(b []byte, off int64) (int, error) {
		n, err := base.ReadAt(b, off)
		reads.Add(1)
		readBytes.Add(int64(n))
		return n, err
	}}
	found := map[string]int{}
	engine := NewEngine(reader, signature.NewSignatureDB(), DefaultConfig())
	if err := engine.Scan(t.Context(), 0, int64(len(data)), nil, func(f *types.RecoveredFile) { found[f.Extension]++ }); err != nil {
		t.Fatal(err)
	}
	return reads.Load(), readBytes.Load(), found
}

func TestUSBScanReusesChunksAndAvoidsFrameDuplicates(t *testing.T) {
	data := usbFixture()
	reads, total, found := scanUSBFixture(t, data)
	t.Logf("reads=%d bytes=%d files=%v", reads, total, found)
	if total > int64(len(data))*11/10 || reads > 10 {
		t.Error("repeated reads of data already scanned")
	}
	if found["pdf"] != 8 || found["jpg"] != 1 || found["mp3"] != 1 || found["aac"] != 1 {
		t.Error("lost a document or emitted frame suffixes")
	}
}

func TestAdjacentAudioStreamsAcrossChunks(t *testing.T) {
	for ext, frame := range map[string][]byte{"mp3": buildMP3Frame(), "aac": buildAACFrame(256)} {
		a := bytes.Repeat(frame, 24)
		data := append(append(append(bytes.Clone(a), make([]byte, 75)...), a...), make([]byte, 512)...)
		var offsets []int64
		err := scanEngine(testutil.NewMemReader(data)).Scan(t.Context(), 0, int64(len(data)), nil, func(f *types.RecoveredFile) {
			if f.Extension == ext {
				if f.Size != int64(len(a)) {
					t.Errorf("%s first unexpected stream size %d at %d", ext, f.Size, f.Offset)
				}
				offsets = append(offsets, f.Offset)
			}
		})
		if err != nil || len(offsets) != 2 || offsets[0] != 0 || offsets[1] != int64(len(a)+75) {
			t.Fatalf("%s: %v offsets=%v", ext, err, offsets)
		}
	}
}

func TestPDFBoundariesAndCheckpoint(t *testing.T) {
	// Header and EOF both straddle different chunk boundaries. An incremental
	// update extends the first document but a second header starts a new file.
	data := make([]byte, 4096)
	copy(data[510:], "%PDF-1.7\n%%EOF\n1 0 obj\n")
	copy(data[1534:], "%%EOF\r\n")
	copy(data[2047:], "%PDF-1.5\n%%EOF\n")
	copy(data[3070:], "%PDF-1.6\ntruncated")
	e := scanEngine(testutil.NewMemReader(data))
	docs := map[int64]int64{}
	err := e.Scan(t.Context(), 0, int64(len(data)), nil, func(f *types.RecoveredFile) {
		if f.Extension == "pdf" {
			if e.CommittedBytes() > f.Offset {
				t.Error("resume would lose unreported PDF", e.CommittedBytes(), f.Offset)
			}
			docs[f.Offset] = f.Size
		}
	})
	if err != nil || len(docs) != 2 || docs[510] != 1031 || docs[2047] != 15 || e.CommittedBytes() != 4096 {
		t.Fatal(err, docs, e.CommittedBytes())
	}
}

func BenchmarkUSBMediaMix(b *testing.B) {
	data := usbFixture()
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for range b.N {
		calls, bytes, _ := scanUSBFixture(b, data)
		b.ReportMetric(float64(calls), "reads/op")
		b.ReportMetric(float64(bytes)/float64(len(data)), "read-amplification")
	}
}

func TestAudioAcrossChunksBoundsTinyDeviceReads(t *testing.T) {
	const chunkSize = 128 << 10
	music := bytes.Repeat(buildMP3Frame(), 1200)
	data := make([]byte, 6*chunkSize)
	copy(data[chunkSize-32:], music)
	r := &countingReader{data: data}
	cfg := DefaultConfig()
	cfg.ChunkSize = chunkSize
	e := NewEngine(r, signature.NewSignatureDB(), cfg)
	var found []int64
	err := e.Scan(t.Context(), 0, int64(len(data)), nil, func(f *types.RecoveredFile) {
		if f.Extension == "mp3" {
			found = append(found, f.Size)
		}
	})
	if err != nil || len(found) != 1 || found[0] != int64(len(music)) || r.readCount.Load() > 24 {
		t.Fatal("wanted one contiguous audio stream without a device read per frame", err, found, r.readCount.Load())
	}
}

func TestPDFTextDoesNotStartAnotherDocument(t *testing.T) {
	data := []byte("%PDF-1.7\n1 0 obj\n(A %PDF string)\nendobj\n%%EOF\n")
	var docs []int64
	err := scanEngine(testutil.NewMemReader(data)).Scan(t.Context(), 0, int64(len(data)), nil, func(f *types.RecoveredFile) {
		if f.Extension == "pdf" {
			docs = append(docs, f.Offset)
		}
	})
	if err != nil || len(docs) != 1 || docs[0] != 0 {
		t.Fatalf("lost outer document %v %v", err, docs)
	}
}
