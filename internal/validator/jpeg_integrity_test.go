package validator

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func texturedJPEG(t *testing.T) []byte {
	t.Helper()
	im := image.NewGray(image.Rect(0, 0, 640, 80))
	for i := range im.Pix {
		im.Pix[i] = byte((i * 37) ^ (i >> 5))
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, &jpeg.Options{Quality: 73}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPartialQuantizationOrder(t *testing.T) {
	b := texturedJPEG(t)
	ref, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	pi, err := PartialDecode(b[:len(b)/2])
	if err != nil {
		t.Fatal(err)
	}
	if pi.DecodedMCUs < 80 {
		t.Fatal(err)
	}
	for y := 0; y < 8; y++ {
		for x := 0; x < 640; x++ {
			got, _, _, _ := pi.Image.At(x, y).RGBA()
			want, _, _, _ := ref.At(x, y).RGBA()
			if got != want {
				t.Fatalf("recovered pixel (%d,%d): got %d want %d", x, y, got/257, want/257)
			}
		}
	}
}

func TestRecoverBeforeFirstRow(t *testing.T) {
	b := texturedJPEG(t)
	for _, size := range []int{1050, 1350} {
		pi, err := PartialDecode(b[:size])
		if err != nil {
			t.Fatal(err)
		}
		if pi.DecodedMCUs < 8 || pi.DecodedMCUs >= 80 {
			t.Fatal("fixture", err, pi.DecodedMCUs)
		}
		if _, ok := JPEGPrefix(t.Context(), b[:size]); !ok {
			t.Errorf("lost %d complete units", pi.DecodedMCUs)
		}
	}
	if _, ok := JPEGPrefix(t.Context(), b[:340]); ok {
		t.Fatal("short prefix")
	}
}

func TestFillBeforeOrdinaryByte(t *testing.T) {
	b := texturedJPEG(t)
	for _, v := range []byte{0, 0xd0, 0xd7, 0xda, 0xd8, 0xd9} {
		i := bytes.IndexByte(b[1024:len(b)-2], v) + 1024
		if i < 1024 || b[i-1] == 255 {
			t.Fatal("fixture", v)
		}
		joined := append(bytes.Clone(b[:i]), bytes.Repeat([]byte{255}, 4096)...)
		joined = append(joined, b[i:]...)
		if !bytes.Equal(CompactJPEG(t.Context(), joined), b) {
			t.Errorf("lost sector before %x", v)
		}
	}
}
