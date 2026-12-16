//go:build !windows || nodynamic

package imagefile

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"testing"

	"github.com/gen2brain/avif"
	"github.com/gen2brain/h265/heic"
)

func TestModernPhotos(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 48))
	for i := 0; i < 64; i++ {
		for j := 0; j < 48; j++ {
			src.SetNRGBA(i, j, color.NRGBA{uint8(3 * i), 100, uint8(4 * j), 255})
		}
	}
	for ext, encode := range map[string]func(*bytes.Buffer) error{
		"heic": func(b *bytes.Buffer) error { return heic.Encode(b, src, heic.EncodeOptions{Quality: 75}) },
		"avif": func(b *bytes.Buffer) error { return avif.Encode(b, src, avif.Options{Speed: 10}) },
	} {
		t.Run(ext, func(t *testing.T) {
			var b bytes.Buffer
			if err := encode(&b); err != nil {
				t.Fatal(err)
			}
			got, err := Inspect(t.Context(), b.Bytes(), ext)
			if err != nil || got.Bounds() != src.Bounds() {
				t.Fatal("decode", err)
			}
			thumb, embedded, err := Thumbnail(t.Context(), b.Bytes(), ext)
			if err != nil || embedded || len(thumb) == 0 {
				t.Fatal("preview", err)
			}
			if _, err = Inspect(t.Context(), b.Bytes()[:b.Len()-10], ext); err == nil || errors.Is(err, ErrUnverified) {
				t.Fatal("truncated container", err)
			}
			if _, err = Inspect(t.Context(), b.Bytes(), "png"); err == nil {
				t.Fatal("accepted renamed file")
			}
		})
	}
}
