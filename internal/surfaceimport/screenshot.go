package surfaceimport

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"
)

// Only a user-supplied association can link a screenshot to another record.
// Never extract a device identity or measurements from the image or its name.
type Screenshot struct {
	MediaType     string `json:"mediaType"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Provenance    string `json:"provenance"`
	RelatedRecord int    `json:"relatedRecord,omitempty"`
	PreviewSHA256 string `json:"previewSHA256"`
}

const (
	maxSide        = 8192
	maxPixels      = 16 << 20
	maxBatchPixels = 96 << 20
)

func screenshotInput(raw []byte, name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg":
		return true
	}
	return bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) || bytes.HasPrefix(raw, []byte("\xff\xd8"))
}

// Reject animated PNGs. Showing only their first frame could be misleading.
func staticPNG(raw []byte) bool {
	for pos := 8; len(raw)-pos >= 12; {
		size := int64(binary.BigEndian.Uint32(raw[pos:]))
		if size > int64(len(raw)-pos-12) {
			return false
		}
		switch string(raw[pos+4 : pos+8]) {
		case "acTL", "fcTL", "fdAT":
			return false
		case "IEND":
			return size == 0 && pos+12 == len(raw)
		}
		pos += 12 + int(size)
	}
	return false
}

func readScreenshot(raw []byte, dir string, remaining *int64) (*Screenshot, error) {
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	var mime string
	switch {
	case bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) && staticPNG(raw):
		config, decode, mime = png.DecodeConfig, png.Decode, "image/png"
	case bytes.HasPrefix(raw, []byte("\xff\xd8")) && bytes.HasSuffix(raw, []byte("\xff\xd9")):
		config, decode, mime = jpeg.DecodeConfig, jpeg.Decode, "image/jpeg"
	default:
		return nil, errors.New("只接受完整的静态 PNG 或 JPEG 截图")
	}
	c, err := config(bytes.NewReader(raw))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > maxPixels {
		return nil, errors.New("截图无效或超过限制，单边最多 8192 像素，单图最多 16 Mi 像素")
	}
	pixels := int64(c.Width * c.Height)
	if pixels > *remaining {
		return nil, errors.New("本批截图总像素超限，请分批导入")
	}
	*remaining -= pixels
	img, err := decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != c.Width || img.Bounds().Dy() != c.Height {
		return nil, errors.New("截图解码失败，请检查原件")
	}
	// Only the decoded pixels reach the HTML renderer. No original metadata,
	// embedded URLs or arbitrary extra payloads are copied into the preview.
	digest, err := writeHashed(filepath.Join(dir, "view.png"), func(w io.Writer) error {
		return png.Encode(w, img)
	})
	if err != nil {
		return nil, err
	}
	return &Screenshot{MediaType: mime, Width: c.Width, Height: c.Height, PreviewSHA256: digest, Provenance: "user-supplied-unverified"}, nil
}
