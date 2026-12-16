package recovery

import (
	"context"
	"io"

	"data-recovery/internal/carver"
	"data-recovery/internal/imagefile"
)

// Bounded positional reads. A filesystem file must never be treated as one
// contiguous physical range. Only carved candidates may look beyond the prefix.
type stitchReader struct {
	ctx       context.Context
	src       io.ReaderAt
	remaining int64
}

func (r *stitchReader) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if int64(len(p)) > r.remaining {
		return 0, io.ErrUnexpectedEOF
	}
	r.remaining -= int64(len(p))
	return r.src.ReadAt(p, off)
}

func stitchImage(ctx context.Context, src io.ReaderAt, off, size int64, ext string) imageCopy {
	if off < 0 || size < 16 || ctx.Err() != nil {
		return imageCopy{}
	}
	const window = 16 << 20
	size = min(size, imagefile.MaxPhotoBytes+window)
	r := &stitchReader{ctx, io.NewSectionReader(src, off, size), 3 * imagefile.MaxPhotoBytes}
	switch imagefile.Format(ext) {
	case "png":
		s := carver.NewPNGStitcher(r)
		s.MaxSearchWindow = min(window, size)
		s.MaxOutputBytes = min(size, imagefile.MaxPhotoBytes)
		if result, err := s.Stitch(0); err == nil && result.FragmentsHit > 0 {
			if _, err := imagefile.Inspect(ctx, result.Data, "png"); err == nil {
				return imageCopy{result.Data, "png", "png-chunks", "按 PNG 块重组，CRC 和解码通过，请复核内容"}
			}
		}
	case "jpeg":
		s := carver.NewJPEGBlockGraphCarver(r)
		s.MaxFileSize = min(size, imagefile.MaxPhotoBytes)
		s.SearchWindow = min(size, window)
		if result, err := s.Carve(0); err == nil && result.Fragmented && result.Stitches > 0 {
			if _, err := imagefile.Inspect(ctx, result.Bytes, "jpg"); err == nil {
				return imageCopy{result.Bytes, "jpg", "jpeg-rst", "按 JPEG 重启标记重组，解码通过，请复核内容"}
			}
		}
	}
	return imageCopy{}
}
