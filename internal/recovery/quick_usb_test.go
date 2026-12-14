package recovery

import (
	"encoding/binary"
	"sync/atomic"
	"testing"

	"data-recovery/internal/disk"
	"data-recovery/internal/testutil"
	"data-recovery/internal/types"
)

type usbReads struct {
	disk.DiskReader
	bytes atomic.Int64
}

func (r *usbReads) ReadAt(b []byte, off int64) (int, error) {
	n, err := r.DiskReader.ReadAt(b, off)
	r.bytes.Add(int64(n))
	return n, err
}

func deletedExfatImage() []byte {
	img := make([]byte, 4<<20)
	le := binary.LittleEndian
	copy(img, "\xeb\x76\x90EXFAT   ")
	le.PutUint64(img[72:], 8192)
	le.PutUint32(img[80:], 8)
	le.PutUint32(img[84:], 8)
	le.PutUint32(img[88:], 32)
	le.PutUint32(img[92:], 128)
	le.PutUint32(img[96:], 5)
	img[108], img[110] = 9, 1
	le.PutUint16(img[510:], 0xaa55)
	root := img[35*512:]
	root[0], root[1] = 0x05, 2
	root[32], root[33], root[35] = 0x40, 3, 7
	le.PutUint64(root[40:], 4)
	le.PutUint32(root[52:], 6)
	le.PutUint64(root[56:], 4)
	root[64] = 0x41
	for i, b := range []byte("DOC.TXT") {
		root[66+i*2] = b
	}
	copy(img[36*512:], "test")
	return img
}

func TestQuickUSBMetadataOnly(t *testing.T) {
	fat, _ := fragmentedFATImage()
	for fs, img := range map[string][]byte{"fat": fat, "exfat": deletedExfatImage()} {
		t.Run(fs, func(t *testing.T) {
			copy(img[1<<20:], "%PDF-1.4\n%%EOF\n")
			r := &usbReads{DiskReader: testutil.NewMemReader(img)}
			e := NewEngine()
			defer e.Shutdown()
			var carving atomic.Bool
			result, err := e.ScanWithReader(r, types.ScanQuick, ScanCallbacks{OnProgress: func(p types.ScanProgress) {
				if p.Phase == "carving" {
					carving.Store(true)
				}
			}})
			if err != nil {
				t.Fatal(err)
			}
			if carving.Load() || len(result.Files) != 1 || result.Files[0].Source != fs {
				t.Fatalf("expected only directory file, got %+v", result.Files)
			}
			if fs == "exfat" && result.Files[0].FileName != "DOC.TXT" {
				t.Fatal(result.Files[0])
			}
			if got := r.bytes.Load(); got >= int64(len(img))/2 || got != result.TotalScanned {
				t.Fatalf("device bytes %d, reported %d of %d", got, result.TotalScanned, len(img))
			}
		})
	}
}

func TestQuickUnrecognizedDoesNotStartCarving(t *testing.T) {
	e := NewEngine()
	defer e.Shutdown()
	img := make([]byte, 2<<20)
	copy(img[1024:], "%PDF-1.7\n%%EOF")
	if _, err := e.ScanWithReader(testutil.NewMemReader(img), types.ScanQuick, ScanCallbacks{}); err == nil {
		t.Fatal("unrecognized metadata must suggest deep scan")
	}
}
