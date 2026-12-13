package bitlocker

import (
	"encoding/binary"
	"errors"
	"io"
	"testing"

	"data-recovery/internal/testutil"
)

type brokenProbe struct {
	*testutil.MemReader
	badOffset int64
}

func (p brokenProbe) ReadAt(b []byte, off int64) (int, error) {
	if off == p.badOffset {
		return 0, io.ErrUnexpectedEOF
	}
	return p.MemReader.ReadAt(b, off)
}

func TestBitLockerProbeReportsShortReads(t *testing.T) {
	buf := make([]byte, 4096)
	binary.LittleEndian.PutUint16(buf[510:], 0xaa55)
	buf[446+4] = 7
	binary.LittleEndian.PutUint32(buf[446+8:], 3)
	copy(buf[1536:], buildBitLockerBoot())
	base := testutil.NewMemReader(buf)
	vols, err := NewScanner(base).FindVolumesFast()
	if err != nil || len(vols) != 1 || vols[0].Offset != 1536 {
		t.Fatalf("vols=%v err=%v", vols, err)
	}
	for _, off := range []int64{0, 512, 1536} {
		_, err := NewScanner(brokenProbe{base, off}).FindVolumesFast()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("read failure at %d ignored: %v", off, err)
		}
	}
	if _, err := NewScanner(brokenProbe{base, 0}).FindVolumes(); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := NewScanner(testutil.NewMemReader(buf[:511])).FindVolumesFast(); err == nil {
		t.Fatal("truncated volume returned success")
	}
}

func TestBitLockerMalformedGPT(t *testing.T) {
	buf := make([]byte, 4096)
	h := buf[512:1024]
	copy(h, "EFI PART")
	binary.LittleEndian.PutUint64(h[72:], ^uint64(0))
	binary.LittleEndian.PutUint32(h[80:], 1)
	binary.LittleEndian.PutUint32(h[84:], 128)
	if _, err := NewScanner(testutil.NewMemReader(buf)).FindVolumesFast(); err == nil {
		t.Fatal("accepted invalid table location")
	}
}
