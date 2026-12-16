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
		for from < len(raw)-1 {
			k := bytes.IndexByte(raw[from:len(raw)-1], 255)
			if k < 0 {
				break
			}
			i := from + k
			from = i + 1
			marker := raw[i+1]
			if marker != 216 && marker != 217 {
				continue
			}
			// Exclude a marker synthesized by the last byte of an inserted
			// sector. A competing SOI with its own FF must stop the search.
			start := i
			for start > 0 && raw[start-1] == 255 {
				start--
			}
			if (i-start+1)%512 == 0 {
				continue
			}
			if marker == 216 {
				return 0
			}
			raw = raw[:i+2]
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
