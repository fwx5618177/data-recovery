package imagefile

import (
	"bytes"
	"encoding/binary"
)

// Only follow the IFD0 -> IFD1 pointer in classic TIFF. Offsets are relative
// to the TIFF header, never to the containing disk or to the APP1 marker.
func tiffDirectory(data []byte, second bool) ([]byte, uint32, bool) {
	if len(data) < 8 {
		return nil, 0, false
	}
	var bo binary.ByteOrder = binary.BigEndian
	switch string(data[:4]) {
	case "II*\x00":
		bo = binary.LittleEndian
	case "MM\x00*":
	default:
		return nil, 0, false
	}
	off := uint64(bo.Uint32(data[4:]))
	for pass := 0; pass < 2; pass++ {
		if off < 8 || off+2 > uint64(len(data)) {
			return nil, 0, false
		}
		end := off + 2 + 12*uint64(bo.Uint16(data[off:]))
		if end+4 > uint64(len(data)) {
			return nil, 0, false
		}
		entries := data[off+2 : end]
		next := bo.Uint32(data[end:])
		if !second {
			return entries, next, true
		}
		if pass == 0 {
			off = uint64(next)
			continue
		}
		var pos, size uint64
		for len(entries) >= 12 {
			if bo.Uint16(entries[2:]) == 4 && bo.Uint32(entries[4:]) == 1 {
				switch bo.Uint16(entries) {
				case 0x201:
					pos = uint64(bo.Uint32(entries[8:]))
				case 0x202:
					size = uint64(bo.Uint32(entries[8:]))
				}
			}
			entries = entries[12:]
		}
		if pos >= end+4 && size >= 4 && size <= MaxBytes && pos+size <= uint64(len(data)) {
			return data[pos : pos+size], next, true
		}
	}
	return nil, 0, false
}

func ExifThumbnail(raw []byte) []byte {
	if bytes.HasPrefix(raw, []byte{0xff, 0xd8}) {
		for i := 2; i+4 <= len(raw) && raw[i] == 0xff; {
			marker := raw[i+1]
			if marker == 0xff {
				i++
				continue
			}
			if marker == 0xda || marker == 0xd9 {
				return nil
			}
			size := int(binary.BigEndian.Uint16(raw[i+2:]))
			if size < 2 || i+2+size > len(raw) {
				return nil
			}
			payload := raw[i+4 : i+2+size]
			if marker == 0xe1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
				raw = payload[6:]
				break
			}
			i += size + 2
		}
	}
	thumb, _, ok := tiffDirectory(raw, true)
	if ok && bytes.HasPrefix(thumb, []byte{0xff, 0xd8}) {
		return thumb
	}
	return nil
}
