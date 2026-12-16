package validator

import (
	"bytes"
	"context"

	"data-recovery/internal/imagefile"
)

// JPEGScanEnd finds the physical end of a complete baseline entropy stream
// without an EOI. Padding on the volume is NOT a length field. Consume exactly
// the blocks implied by SOF/SOS, without allocating pixels or running IDCT.
// Zero means that the boundary could not be established.
func JPEGScanEnd(ctx context.Context, data []byte) int {
	end, _ := JPEGExtent(ctx, data)
	return end
}

// JPEGPrefix also reports a decodable prefix cut short at its physical end.
// Require at least four MCUs and either a row or eight complete units. Neither a header
// nor a failure in the middle of unrelated trailing bytes is sufficient.
func JPEGPrefix(ctx context.Context, data []byte) (int, bool) {
	end, prefix := JPEGExtent(ctx, data)
	return end, prefix > 0 && prefix == len(data)
}

// JPEGExtent distinguishes a verified scan end from a partial carving bound.
// With unrelated bytes after a corrupt MCU, retain only through the last
// complete MCU, including a shared final byte but excluding Huffman lookahead.
// The partial bound must never be treated as evidence of a complete file.
func JPEGExtent(ctx context.Context, data []byte) (int, int) {
	if len(data) > imagefile.MaxPhotoBytes {
		return 0, 0
	}
	d := partialDecoder{data: data}
	if d.parseSegments() != nil || d.sof == nil || d.sos == nil || d.sof.marker != 0xc0 ||
		d.parseSOF() != nil || d.parseSOS() != nil || d.parseDQTs() != nil || d.parseDHTs() != nil {
		return 0, 0
	}
	for cs := 1; cs <= d.componentCount; cs++ {
		for _, q := range d.qTables[d.components[cs].qSelect] {
			if q == 0 {
				return 0, 0
			}
		}
	}
	br := bitReader{data: data[d.entropyStart:]}
	nx := (d.width-1)/(8*d.maxHSamp) + 1
	ny := (d.height-1)/(8*d.maxVSamp) + 1
	var dc [4]int32
	var block [64]int32
	for i := 0; i < nx*ny; i++ {
		if i%256 == 0 && ctx.Err() != nil {
			return 0, 0
		}
		if d.restart > 0 && i > 0 && i%d.restart == 0 {
			end, ok := br.alignedEnd()
			if !ok || end+2 > len(br.data) || br.data[end] != 0xff || br.data[end+1] != 0xd0+byte((i/d.restart-1)%8) {
				return 0, 0
			}
			br = bitReader{data: br.data, pos: end + 2}
			dc = [4]int32{}
		}
		before := br
		for cs := 1; cs <= d.componentCount; cs++ {
			c := d.components[cs]
			for j := 0; j < c.blocksPerMCU; j++ {
				if d.decodeBlock(&br, c, &dc[cs-1], &block) != nil {
					if i < max(min(nx, 8), 4) || ctx.Err() != nil {
						return 0, 0
					}
					if len(br.data)-br.pos <= 1 {
						return 0, len(data)
					}
					if i >= nx && i >= 8 {
						pos, _ := before.alignedEnd()
						return 0, d.entropyStart + pos
					}
					return 0, 0
				}
			}
		}
	}
	end, ok := br.alignedEnd()
	if !ok {
		return 0, 0
	}
	return d.entropyStart + end, 0
}

// Huffman lookahead can leave a whole unused byte, including a stuffed FF.
// T.81 B.1.1.5 requires any final partial byte to be padded with one bits.
func (br *bitReader) alignedEnd() (int, bool) {
	end := br.pos
	for unread := br.nbits / 8; unread > 0; unread-- {
		end--
		if end > 0 && br.data[end] == 0 && br.data[end-1] == 0xff {
			end--
		}
	}
	n := br.nbits % 8
	return end, br.accum>>(br.nbits-n) == (1<<n)-1
}

// Check a progressive scan only at an independently observed boundary. The
// baseline coefficient walker cannot interpret progressive refinement scans.
func ProgressiveJPEGPrefix(ctx context.Context, data []byte) int {
	if len(data) == 0 || len(data) > imagefile.MaxPhotoBytes-2 || ctx.Err() != nil {
		return 0
	}
	tmp := make([]byte, len(data)+2)
	copy(tmp, data)
	tmp[len(data)], tmp[len(data)+1] = 0xff, 0xd9
	if bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		return 0
	}
	if _, err := imagefile.Inspect(ctx, tmp, "jpg"); err != nil {
		return 0
	}
	return len(data)
}
