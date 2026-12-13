// Package zipstructure locates a single contiguous ZIP archive in a larger
// medium. It inspects metadata only and never decompresses untrusted payloads.
package zipstructure

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"math"
)

const (
	EOCD       = "PK\x05\x06"
	endSize    = 22
	maxComment = 65535
)

var le = binary.LittleEndian

func readAt(r io.ReaderAt, p []byte, off int64) bool {
	if off < 0 {
		return false
	}
	n, _ := r.ReadAt(p, off)
	return n == len(p)
}

// Bounds calculates [start,end) from an EOCD at pos. A later archive's
// directory offsets identify its own base, never the preceding archive.
// Spanned archives require other volumes, so cannot be carved as one file.
func Bounds(r io.ReaderAt, pos, limit, maxSize int64) (start, end int64, ok bool) {
	var tail [endSize]byte
	if pos < 0 || limit < pos || limit-pos < endSize || !readAt(r, tail[:], pos) ||
		string(tail[:4]) != EOCD || le.Uint32(tail[4:]) != 0 || le.Uint16(tail[8:]) != le.Uint16(tail[10:]) {
		return 0, 0, false
	}
	comment := int64(le.Uint16(tail[20:]))
	if comment > limit-pos-endSize {
		return 0, 0, false
	}
	end = pos + endSize + comment
	entries := int64(le.Uint16(tail[10:]))
	size := int64(le.Uint32(tail[12:]))
	off := int64(le.Uint32(tail[16:]))
	dirEnd := pos
	if entries == math.MaxUint16 || size == math.MaxUint32 || off == math.MaxUint32 {
		var z [56 + 20]byte // ZIP64 end record followed by its locator
		dirEnd -= int64(len(z))
		if !readAt(r, z[:], dirEnd) || string(z[:4]) != "PK\x06\x06" || le.Uint64(z[4:]) != 44 ||
			le.Uint64(z[16:]) != 0 || le.Uint64(z[24:]) != le.Uint64(z[32:]) ||
			string(z[56:60]) != "PK\x06\x07" || le.Uint32(z[60:]) != 0 || le.Uint32(z[72:]) != 1 {
			return 0, 0, false
		}
		entries = int64(le.Uint64(z[32:]))
		size = int64(le.Uint64(z[40:]))
		off = int64(le.Uint64(z[48:]))
		if off < 0 || size < 0 || size > dirEnd || off > dirEnd-size || int64(le.Uint64(z[64:])) != off+size {
			return 0, 0, false
		}
	}
	if entries <= 0 || entries > size/46 || size > dirEnd || off < 30 || off > dirEnd-size {
		return 0, 0, false
	}
	start = dirEnd - size - off
	if end-start > maxSize || !validDirectory(r, start, off, size, entries) {
		return 0, 0, false
	}
	// A comment must be physically present, even when limit is a search cap.
	var last [1]byte
	if comment > 0 && !readAt(r, last[:], end-1) {
		return 0, 0, false
	}
	return start, end, true
}

// Stream over the directory once with bounded memory. Check every record's
// lengths and require a reference to the local header at the computed base.
func validDirectory(r io.ReaderAt, base, off, size, entries int64) bool {
	var first [30]byte
	if !readAt(r, first[:], base) || string(first[:4]) != "PK\x03\x04" ||
		30+int64(le.Uint16(first[26:]))+int64(le.Uint16(first[28:])) > off {
		return false
	}
	br := bufio.NewReaderSize(io.NewSectionReader(r, base+off, size), int(min(size, 32<<10)))
	var hdr [46]byte
	var foundBase bool
	for range entries {
		if _, err := io.ReadFull(br, hdr[:]); err != nil || string(hdr[:4]) != "PK\x01\x02" || le.Uint16(hdr[34:]) != 0 {
			return false
		}
		local := int64(le.Uint32(hdr[42:]))
		if local > off-30 {
			return false
		}
		if local == 0 {
			if le.Uint16(hdr[28:]) != le.Uint16(first[26:]) || le.Uint16(hdr[10:]) != le.Uint16(first[8:]) {
				return false
			}
			foundBase = true
		}
		variable := int(le.Uint16(hdr[28:])) + int(le.Uint16(hdr[30:])) + int(le.Uint16(hdr[32:]))
		size -= int64(len(hdr) + variable)
		if size < 0 {
			return false
		}
		if _, err := br.Discard(variable); err != nil {
			return false
		}
	}
	return size == 0 && foundBase
}

// ValidRange verifies both ends of a candidate, including the exact length
// of its comment. A signature inside a file or an adjacent ZIP is insufficient.
func ValidRange(r io.ReaderAt, offset, size int64) bool {
	if offset < 0 || size < endSize || offset > math.MaxInt64-size {
		return false
	}
	end := offset + size
	buf := make([]byte, min(size, endSize+maxComment))
	pos := end - int64(len(buf))
	if !readAt(r, buf, pos) {
		return false
	}
	for search := buf[:len(buf)-endSize+4]; len(search) >= 4; {
		i := bytes.LastIndex(search, []byte(EOCD))
		if i < 0 {
			break
		}
		if i+endSize+int(le.Uint16(buf[i+20:])) == len(buf) {
			if base, stop, ok := Bounds(r, pos+int64(i), end, size); ok && base == offset && stop == end {
				return true
			}
		}
		search = search[:i]
	}
	return false
}
