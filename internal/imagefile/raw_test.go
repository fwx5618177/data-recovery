package imagefile

import (
	"encoding/binary"
	"errors"
	"os"
	"testing"
)

// A minimal 16-bit Bayer DNG, deliberately without an embedded JPEG.
func bayerDNG() []byte {
	const side = 128
	const offset = 512
	b := make([]byte, offset+side*side*2)
	le := binary.LittleEndian
	copy(b, "II*\x00\x08")
	fields := [][3]uint32{
		{256, 4, side}, {257, 4, side}, {258, 3, 16}, {259, 3, 1}, {262, 3, 32803},
		{273, 4, offset}, {277, 3, 1}, {278, 4, side}, {279, 4, side * side * 2}, {284, 3, 1},
		{33421, 3, 0x20002}, {33422, 1, 0x02010100},
		{50706, 1, 0x401}, {50707, 1, 0x101}, {50708, 2, 316},
		{50717, 4, 65535}, {50721, 10, 352}, {50778, 3, 21},
	}
	le.PutUint16(b[8:], uint16(len(fields)))
	for i, f := range fields {
		d := b[10+i*12:]
		le.PutUint16(d, uint16(f[0]))
		le.PutUint16(d[2:], uint16(f[1]))
		count := uint32(1)
		switch f[0] {
		case 33421:
			count = 2
		case 33422, 50706, 50707:
			count = 4
		case 50708:
			count = 12
		case 50721:
			count = 9
		}
		le.PutUint32(d[4:], count)
		le.PutUint32(d[8:], f[2])
	}
	copy(b[316:], "Test Camera")
	for i := 0; i < 9; i++ {
		if i%4 == 0 {
			le.PutUint32(b[352+8*i:], 1)
		}
		le.PutUint32(b[356+8*i:], 1)
	}
	for i := 0; i < side*side; i++ {
		le.PutUint16(b[offset+2*i:], uint16(1024+i*2))
	}
	return b
}

func TestRawOptIn(t *testing.T) {
	t.Setenv("DATA_RECOVERY_LIBRAW", "")
	raw := bayerDNG()
	if _, err := Inspect(t.Context(), raw, "dng"); !errors.Is(err, ErrUnverified) {
		t.Fatal(err)
	}
	t.Setenv("DATA_RECOVERY_LIBRAW", "dcraw_emu")
	t.Setenv("DATA_RECOVERY_RAW_TEMP", t.TempDir())
	if _, err := Inspect(t.Context(), raw, "dng"); !errors.Is(err, ErrUnverified) {
		t.Fatal("must refuse relative decoder", err)
	}
}

func TestRawLibRaw(t *testing.T) {
	if os.Getenv("DATA_RECOVERY_LIBRAW") != "1" {
		t.Skip("requires configured LibRaw dcraw_emu")
	}
	tmp := t.TempDir()
	t.Setenv("DATA_RECOVERY_RAW_TEMP", tmp)
	im, err := Inspect(t.Context(), bayerDNG(), "dng")
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds().Dx() != 128 || im.Bounds().Dy() != 128 {
		t.Fatal(im.Bounds())
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
}
