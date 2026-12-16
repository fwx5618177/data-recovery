//go:build !windows || nodynamic

package recovery

import (
	"bytes"
	"image"
	"os"
	"testing"

	"data-recovery/internal/types"
	"github.com/gen2brain/avif"
	"github.com/gen2brain/h265/heic"
)

func TestModernCarving(t *testing.T) {
	src := image.NewGray(image.Rect(0, 0, 96, 64))
	for i := range src.Pix {
		src.Pix[i] = byte(i)
	}
	for ext, encode := range map[string]func(*bytes.Buffer) error{
		"heic": func(b *bytes.Buffer) error { return heic.Encode(b, src, heic.EncodeOptions{Quality: 75}) },
		"avif": func(b *bytes.Buffer) error { return avif.Encode(b, src, avif.Options{Speed: 10}) },
	} {
		t.Run(ext, func(t *testing.T) {
			var b bytes.Buffer
			checkReview(t, encode(&b))
			vol := make([]byte, 2<<20)
			copy(vol[4096:], b.Bytes())
			e := NewEngine()
			defer e.Shutdown()
			result, err := e.Scan(reviewImage(t, vol), types.ScanDeep, ScanCallbacks{})
			checkReview(t, err)
			for _, f := range result.Files {
				if f.Offset != 4096 {
					continue
				}
				if f.Extension != ext && !(ext == "heic" && f.Extension == "heif") {
					t.Fatalf("detected %s", f.Extension)
				}
				_, err := e.PreviewImage(f.ID)
				checkReview(t, err)
				r, err := e.Recover([]string{f.ID}, t.TempDir(), RecoverCallbacks{})
				checkReview(t, err)
				rec := r.Records[0]
				if rec.Image == nil || rec.Image.Status != "decoded" || rec.State != RecoveryStateSuccess {
					t.Fatalf("record %+v", rec)
				}
				data, err := os.ReadFile(rec.OutputPath)
				checkReview(t, err)
				if !bytes.Equal(data, b.Bytes()) {
					t.Fatal("export does not match input")
				}
				return
			}
			t.Fatalf("not found %x", b.Bytes()[:16])
		})
	}
}
