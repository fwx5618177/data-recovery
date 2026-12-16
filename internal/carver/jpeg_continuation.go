package carver

import (
	"bytes"
	"context"

	"data-recovery/internal/disk"
	"data-recovery/internal/imagefile"
	"data-recovery/internal/validator"
)

// A tentative run inside a JPEG can be valid compressed data, missing
// pixels, or an inserted extent. Cross it only with a verified endpoint.
func continuedJPEG(ctx context.Context, r disk.DiskReader, off, limit int64, raw []byte) int64 {
	budget := min(limit-off, int64(imagefile.MaxPhotoBytes), int64(len(raw))+16<<20)
	var buf [32768]byte
	for int64(len(raw)) < budget && ctx.Err() == nil {
		n, err := r.ReadAt(buf[:min(int64(len(buf)), budget-int64(len(raw)))], off+int64(len(raw)))
		if n <= 0 {
			return 0
		}
		from := len(raw) - 1
		raw = append(raw, buf[:n]...)
		next := bytes.Index(raw[from:], []byte{255, 216})
		end := bytes.Index(raw[from:], []byte{255, 217})
		if next >= 0 && (end < 0 || next < end) {
			return 0
		}
		if end >= 0 {
			raw = raw[:from+end+2]
			if validator.JPEGScanEnd(ctx, raw) == len(raw)-2 || validator.CompactJPEG(ctx, raw) != nil {
				return int64(len(raw))
			}
			return 0
		}
		if err != nil {
			return 0
		}
	}
	return 0
}
