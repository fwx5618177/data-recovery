package validator

import (
	"bytes"
	"context"

	"data-recovery/internal/imagefile"
)

var zeroRun, ffRun = bytes.Repeat([]byte{0}, 64), bytes.Repeat([]byte{255}, 64)

// CompactJPEG tries a single bounded hypothesis for inserted fill runs.
// Do not rewrite a complete entropy stream, even if it contains long runs.
// In particular, never strip bytes from an APP segment or quantization table.
func CompactJPEG(ctx context.Context, raw []byte) []byte {
	if len(raw) > imagefile.MaxPhotoBytes || !bytes.HasSuffix(raw, []byte{255, 217}) || (!bytes.Contains(raw, zeroRun) && !bytes.Contains(raw, ffRun)) || ctx.Err() != nil {
		return nil
	}
	d := partialDecoder{data: raw}
	if d.parseSegments() != nil || d.sof == nil || d.sof.marker != 0xc0 || d.sos == nil || d.entropyStart >= len(raw)-2 {
		return nil
	}
	end := len(raw) - 2
	if JPEGScanEnd(ctx, raw) == end {
		return nil
	}
	var out []byte
	start, gaps, skipped := 0, 0, 0
	for i := d.entropyStart; i < end; {
		if i%8192 == 0 && ctx.Err() != nil {
			return nil
		}
		b := raw[i]
		if b != 0 && b != 255 {
			i++
			continue
		}
		j := i + 1
		for j < end && raw[j] == b {
			j++
		}
		// If the entire run is an integral number of sectors the next
		// ordinary byte may look like a marker code or a stuffed zero.
		// A real marker following inserted sectors adds its own FF.
		if b == 255 && j < end && (j-i)%512 != 0 {
			if raw[j] == 216 || raw[j] == 217 || raw[j] == 218 {
				return nil
			}
			if raw[j] == 0 || (raw[j] >= 208 && raw[j] <= 215) {
				j--
			}
		}
		if j-i < 64 {
			i = max(i+1, j)
			continue
		}
		// An inserted sector can touch a real 00 or FF, including a
		// split FF 00 escape. Prefer a sector-sized deletion and retain
		// up to three matching neighbors. The full scan must still verify.
		if n := j - i; n >= 512 && n%512 <= 3 {
			i += n % 512
		} else if b == 0 && i > d.entropyStart && raw[i-1] == 255 {
			i++
		}
		gaps++
		skipped += j - i
		if gaps > 8 || skipped > 16<<20 {
			return nil
		}
		out = append(out, raw[start:i]...)
		start, i = j, j
	}
	if gaps == 0 {
		return nil
	}
	out = append(out, raw[start:]...)
	if JPEGScanEnd(ctx, out) != len(out)-2 {
		return nil
	}
	if _, err := imagefile.Inspect(ctx, out, "jpg"); err != nil {
		return nil
	}
	return out
}
