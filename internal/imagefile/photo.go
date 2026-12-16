package imagefile

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/gen2brain/h265/heic"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

// Larger budgets apply only to explicit photo recovery. OCR and directory
// hashing retain their lower per-file limits.
const MaxPhotoBytes = 64 << 20
const MaxPhotoPixels = 64_000_000

func ValidPhotoDimensions(w, h int) bool {
	return w > 0 && h > 0 && w <= 16384 && h <= 16384 && int64(w)*int64(h) <= MaxPhotoPixels
}

var smallSlots = make(chan struct{}, 4)
var decodeSlot = make(chan struct{}, 1)

// ErrUnverified means that the codec or the resource budget prevents a
// verdict. Preserve these files and keep them out of the decoded count.
var ErrUnverified = errors.New("未能完整验证图片")

func Format(ext string) string {
	switch s := strings.ToLower(strings.TrimPrefix(ext, ".")); s {
	case "jpg", "jpeg", "jpe", "jfif":
		return "jpeg"
	case "tif", "tiff":
		return "tiff"
	case "heic", "heif":
		return "heic"
	case "png", "bmp", "webp", "gif", "avif":
		return s
	}
	return ""
}

func Inspect(ctx context.Context, raw []byte, ext string) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(raw) > MaxPhotoBytes {
		return nil, fmt.Errorf("%w：文件超过 64 MiB", ErrUnverified)
	}
	slot := decodeSlot
	if name := Format(ext); (name == "jpeg" || name == "png") && len(raw) <= 4<<20 {
		if cfg, format, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && format == name && ValidPhotoDimensions(cfg.Width, cfg.Height) && cfg.Width*cfg.Height <= 1<<20 {
			slot = smallSlots
		}
	}
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	want := Format(ext)
	if want == "heic" || want == "avif" {
		if err := checkContainer(raw, ext); err != nil {
			return nil, err
		}
		if want == "avif" && !avifEnabled {
			return nil, fmt.Errorf("%w：AVIF 需要 nodynamic 构建", ErrUnverified)
		}
	}
	if want == "webp" && len(raw) >= 21 && string(raw[:4]) == "RIFF" && string(raw[8:16]) == "WEBPVP8X" && raw[20]&2 != 0 {
		return nil, fmt.Errorf("%w：WebP 动画", ErrUnverified)
	}
	if rawFormat(ext) {
		return decodeRaw(ctx, raw, ext)
	}
	if want == "" {
		return nil, checkContainer(raw, ext)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		var ju jpeg.UnsupportedError
		var pu png.UnsupportedError
		if errors.As(err, &ju) || errors.As(err, &pu) || strings.Contains(strings.ToLower(err.Error()), "unsupported") {
			return nil, fmt.Errorf("%w：%v", ErrUnverified, err)
		}
		return nil, fmt.Errorf("图片头无法解析：%w", err)
	}
	if format != want {
		return nil, fmt.Errorf("实际格式 %s 与扩展名 %s 不一致", format, ext)
	}
	if !ValidPhotoDimensions(cfg.Width, cfg.Height) {
		return nil, fmt.Errorf("%w：单边超过 16384 像素或总像素超过 6400 万", ErrUnverified)
	}
	r := bytes.NewReader(raw)
	var img image.Image
	kind := want
	if want == "heic" {
		img, err = heic.Decode(r, heic.Options{FrameSizeLimit: MaxPhotoPixels, Threads: 2})
	} else if want == "gif" {
		// gif.Decode accepts a ByteReader directly. image.Decode would add
		// buffering and hide unread frames and the trailer from this check.
		img, err = gif.Decode(r)
	} else {
		img, kind, err = image.Decode(r)
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unsupported") {
			return nil, fmt.Errorf("%w：%v", ErrUnverified, err)
		}
		return nil, fmt.Errorf("图片解码失败：%w", err)
	}
	if kind != want || !ValidPhotoDimensions(img.Bounds().Dx(), img.Bounds().Dy()) {
		return nil, errors.New("解码格式或尺寸异常")
	}
	// A decodable first frame does not establish multi-frame integrity.
	switch kind {
	case "heic", "avif":
		if sequenceBrand(raw) {
			return img, fmt.Errorf("%w：仅验证图像序列首帧", ErrUnverified)
		}

	case "gif":
		if raw[len(raw)-1] != 0x3b {
			return nil, errors.New("GIF 缺少结束标记")
		}
		if r.Len() != 1 {
			return img, fmt.Errorf("%w：仅验证 GIF 首帧", ErrUnverified)
		}
	case "png":
		if animatedPNG(raw) {
			return img, fmt.Errorf("%w：仅验证 APNG 首帧", ErrUnverified)
		}
	case "tiff":
		_, next, ok := tiffDirectory(raw, false)
		if !ok || next != 0 {
			return img, fmt.Errorf("%w：仅验证 TIFF 首页", ErrUnverified)
		}
	case "webp":
		if len(raw) < 12 || uint64(binary.LittleEndian.Uint32(raw[4:]))+8 != uint64(len(raw)) {
			return nil, errors.New("WebP 容器长度不符")
		}
	}
	return img, ctx.Err()
}

// Thumbnail renders a bounded JPEG for the webview. Never send a truncated
// prefix of a compressed stream as a complete image.
func Thumbnail(ctx context.Context, raw []byte, ext string) ([]byte, bool, error) {
	img, err := Inspect(ctx, raw, ext)
	embedded := false
	if img == nil {
		if thumb := ExifThumbnail(raw); len(thumb) > 0 {
			img, err = Inspect(ctx, thumb, "jpg")
			embedded = true
		}
	}
	if img == nil {
		return nil, false, err
	}
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if side := max(w, h); side > 1280 {
		dst := image.NewRGBA(image.Rect(0, 0, max(1, w*1280/side), max(1, h*1280/side)))
		draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
		img = dst
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 88}); err != nil {
		return nil, false, err
	}
	return b.Bytes(), embedded, nil
}
