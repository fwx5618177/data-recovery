package imagefile

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
)

func TestPhotoCodecs(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 24, 15))
	for ext, encode := range map[string]func(*bytes.Buffer) error{
		"bmp": func(b *bytes.Buffer) error { return bmp.Encode(b, g) },
		"gif": func(b *bytes.Buffer) error { return gif.Encode(b, g, nil) },
		"tif": func(b *bytes.Buffer) error { return tiff.Encode(b, g, nil) },
		"webp": func(b *bytes.Buffer) error {
			data, err := base64.StdEncoding.DecodeString("UklGRhoAAABXRUJQVlA4TA0AAAAvAAAAEAcQERGIiP4HAA==")
			b.Write(data)
			return err
		},
	} {
		t.Run(ext, func(t *testing.T) {
			var b bytes.Buffer
			if err := encode(&b); err != nil {
				t.Fatal(err)
			}
			if _, err := Inspect(t.Context(), b.Bytes(), ext); err != nil {
				t.Fatal(err)
			}
			if _, err := Inspect(t.Context(), b.Bytes(), "jpg"); err == nil {
				t.Fatal("extension mismatch")
			}
		})
	}
}

func TestThumbnailFromDamagedOriginal(t *testing.T) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 16, 12)), nil); err != nil {
		t.Fatal(err)
	}
	d := make([]byte, 44)
	copy(d, "II*\x00")
	le := binary.LittleEndian
	le.PutUint32(d[4:], 8)
	le.PutUint32(d[10:], 14)
	le.PutUint16(d[14:], 2)
	for i, v := range []uint32{44, uint32(b.Len())} {
		p := d[16+i*12:]
		le.PutUint16(p, uint16(0x201+i))
		le.PutUint16(p[2:], 4)
		le.PutUint32(p[4:], 1)
		le.PutUint32(p[8:], v)
	}
	d = append(d, b.Bytes()...)
	app := []byte{255, 216, 255, 225, 0, 0, 'E', 'x', 'i', 'f', 0, 0}
	binary.BigEndian.PutUint16(app[4:], uint16(8+len(d)))
	for ext, raw := range map[string][]byte{"jpg": append(app, d...), "nef": d} {
		if !bytes.Equal(ExifThumbnail(raw), b.Bytes()) {
			t.Fatal(ext)
		}
		thumb, embedded, err := Thumbnail(t.Context(), raw, ext)
		if err != nil || !embedded || len(thumb) == 0 {
			t.Fatal(ext, err)
		}
		if _, err := Inspect(t.Context(), raw, ext); err == nil {
			t.Fatal("accepted thumbnail for original")
		}
	}
	le.PutUint32(d[24:], 0xfffffff0)
	if ExifThumbnail(d) != nil {
		t.Fatal("followed invalid offset")
	}
}

func TestPhotoContainers(t *testing.T) {
	for _, ext := range []string{"heic", "avif", "cr3", "nef", "dng"} {
		if _, err := Inspect(t.Context(), make([]byte, 500), ext); err == nil || errors.Is(err, ErrUnverified) {
			t.Errorf("invalid %s container: %v", ext, err)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	withChunks := bytes.Clone(b.Bytes()[:33])
	for _, chunk := range []string{"tEXtfoo\x00bar", "acTL\x00\x00\x00\x02\x00\x00\x00\x00"} {
		withChunks = binary.BigEndian.AppendUint32(withChunks, uint32(len(chunk)-4))
		withChunks = append(withChunks, chunk...)
		withChunks = binary.BigEndian.AppendUint32(withChunks, crc32.ChecksumIEEE([]byte(chunk)))
	}
	withChunks = append(withChunks, b.Bytes()[33:]...)
	if _, err := Inspect(t.Context(), withChunks, "png"); !errors.Is(err, ErrUnverified) {
		t.Fatal("APNG", err)
	}
}
