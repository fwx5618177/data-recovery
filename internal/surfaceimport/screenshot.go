package surfaceimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"path/filepath"
	"strings"

	"data-recovery/internal/surface"
	"golang.org/x/net/html"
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
	maxReportScreenshots = 8
	maxReportPixels      = 32 << 20
	maxSide              = 8192
	maxPixels            = 16 << 20
	maxBatchPixels       = 96 << 20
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

func decodeScreenshot(raw []byte, remaining *int64) (*Screenshot, image.Image, error) {
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	var mime string
	switch {
	case bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) && staticPNG(raw):
		config, decode, mime = png.DecodeConfig, png.Decode, "image/png"
	case bytes.HasPrefix(raw, []byte("\xff\xd8")) && bytes.HasSuffix(raw, []byte("\xff\xd9")):
		config, decode, mime = jpeg.DecodeConfig, jpeg.Decode, "image/jpeg"
	default:
		return nil, nil, errors.New("只接受完整的静态 PNG 或 JPEG 截图")
	}
	c, err := config(bytes.NewReader(raw))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > maxPixels {
		return nil, nil, errors.New("截图无效或超过限制，单边最多 8192 像素，单图最多 16 Mi 像素")
	}
	pixels := int64(c.Width * c.Height)
	if pixels > *remaining {
		return nil, nil, errors.New("本批截图总像素超限，请分批导入")
	}
	*remaining -= pixels
	img, err := decode(bytes.NewReader(raw))
	if err != nil || img.Bounds().Dx() != c.Width || img.Bounds().Dy() != c.Height {
		return nil, nil, errors.New("截图解码失败，请检查原件")
	}
	return &Screenshot{MediaType: mime, Width: c.Width, Height: c.Height, Provenance: "user-supplied-unverified"}, img, nil
}

func readScreenshot(raw []byte, dir string, remaining *int64) (*Screenshot, error) {
	shot, img, err := decodeScreenshot(raw, remaining)
	if err != nil {
		return nil, err
	}
	// Only the decoded pixels reach the HTML renderer. No original metadata,
	// embedded URLs or arbitrary extra payloads are copied into the preview.
	digest, err := writeHashed(filepath.Join(dir, "view.png"), func(w io.Writer) error {
		return png.Encode(w, img)
	})
	if err != nil {
		return nil, err
	}
	shot.PreviewSHA256 = digest
	return shot, nil
}

// Snapshot the exact files chosen before scanning. A long scan must not
// attach a newer, possibly unrelated screenshot later saved to the same path.
func PrepareScreenshots(paths []string) ([]surface.ReportScreenshot, error) {
	if len(paths) < 1 || len(paths) > maxReportScreenshots {
		return nil, errors.New("请选择 1–8 张 PNG 或 JPEG 截图")
	}
	remaining := int64(maxReportPixels)
	var shots []surface.ReportScreenshot
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, errors.New("请选择本地截图文件")
		}
		raw, err := rawFile(path)
		if err != nil {
			return nil, err
		}
		_, img, err := decodeScreenshot(raw, &remaining)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		var buf bytes.Buffer
		if err = png.Encode(&buf, img); err != nil {
			return nil, err
		}
		shots = append(shots, surface.ReportScreenshot{Name: filepath.Base(path), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), PNG: buf.Bytes()})
	}
	return shots, nil
}

// ReadReportScreenshots only accepts the standalone report we can reproduce
// from this result and the embedded pixels. Never pass archived HTML, a URL or
// a filename from it to a browser. Re-render with fresh, decoded PNGs.
func ReadReportScreenshots(reader io.Reader, result *surface.Result) ([]surface.ReportScreenshot, error) {
	original := sha256.New()
	z := html.NewTokenizer(io.TeeReader(reader, original))
	// A 16 Mpx PNG may have four 16-bit channels, plus base64 overhead.
	z.SetMaxBuf(180 << 20)
	var shots []surface.ReportScreenshot
	remaining := int64(maxReportPixels)
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if z.Err() != io.EOF {
				return nil, z.Err()
			}
			break
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		name, more := z.TagName()
		if string(name) != "img" {
			continue
		}
		if len(shots) >= maxReportScreenshots {
			return nil, errors.New("附图数量超限")
		}
		var shot surface.ReportScreenshot
		var src []byte
		for more {
			key, value, next := z.TagAttr()
			more = next
			switch string(key) {
			case "data-name":
				shot.Name = string(value)
			case "data-original-sha256":
				shot.SHA256 = string(value)
			case "src":
				src = value
			}
		}
		data, ok := bytes.CutPrefix(src, []byte("data:image/png;base64,"))
		if !ok || len(shot.Name) == 0 || len(shot.Name) > 4096 || len(shot.SHA256) != 2*sha256.Size {
			return nil, errors.New("截图信息不完整")
		}
		if _, err := hex.DecodeString(shot.SHA256); err != nil {
			return nil, err
		}
		raw, err := base64.StdEncoding.AppendDecode(nil, data)
		if err != nil {
			return nil, err
		}
		_, img, err := decodeScreenshot(raw, &remaining)
		if err != nil {
			return nil, err
		}
		var pngData bytes.Buffer
		if err = png.Encode(&pngData, img); err != nil {
			return nil, err
		}
		shot.PNG = pngData.Bytes()
		shots = append(shots, shot)
	}
	expected := sha256.New()
	if err := result.HTMLWithScreenshots(expected, shots); err != nil {
		return nil, err
	}
	if len(shots) == 0 || !bytes.Equal(expected.Sum(nil), original.Sum(nil)) {
		return nil, errors.New("带图报告与当前结果或模板不一致")
	}
	return shots, nil
}
