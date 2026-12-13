package ocr

import (
	"bytes"
	"encoding/binary"
	"image"

	"data-recovery/internal/imagefile"
)

// Tesseract accepts non-image inputs such as lists of filesystem paths.
// Feed only supported, dimension-checked images, never the original path.
// BMP, TIFF and WebP are decoded by Tesseract's own image libraries.
func validImage(b []byte) bool {
	if len(b) < 12 || len(b) > imagefile.MaxBytes {
		return false
	}
	switch string(b[:2]) {
	case "BM":
		le := binary.LittleEndian
		if len(b) < 54 || le.Uint32(b[14:]) < 40 || le.Uint16(b[26:]) != 1 {
			return false
		}
		h := int(int32(le.Uint32(b[22:])))
		if h < 0 {
			h = -h
		}
		return imagefile.ValidDimensions(int(le.Uint32(b[18:])), h)
	case "II", "MM":
		return validTIFF(b)
	case "RI":
		return validWebP(b)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	return err == nil && (format == "png" || format == "jpeg" || format == "gif") && imagefile.ValidDimensions(cfg.Width, cfg.Height)
}

// Check every page of a classic TIFF and enforce a combined pixel limit.
// Each dimension must appear once, inline, as a SHORT or LONG.
func validTIFF(b []byte) bool {
	var order binary.ByteOrder = binary.LittleEndian
	if b[0] == 'M' {
		order = binary.BigEndian
	}
	u16, u32 := order.Uint16, order.Uint32
	if u16(b[2:]) != 42 {
		return false
	}
	next := int(u32(b[4:]))
	pixels := 0
	for range 32 {
		if next < 8 || next > len(b)-2 {
			return false
		}
		n := int(u16(b[next:]))
		if n < 2 || n > 4096 || next+2+n*12+4 > len(b) {
			return false
		}
		width, height := 0, 0
		pos := next + 2
		for range n {
			field := b[pos : pos+12]
			pos += 12
			tag := u16(field)
			if tag != 256 && tag != 257 {
				continue
			}
			if u32(field[4:]) != 1 {
				return false
			}
			var v int
			switch u16(field[2:]) {
			case 3:
				v = int(u16(field[8:]))
			case 4:
				v = int(u32(field[8:]))
			default:
				return false
			}
			if v <= 0 {
				return false
			}
			if tag == 256 && width == 0 {
				width = v
			} else if tag == 257 && height == 0 {
				height = v
			} else {
				return false
			}
		}
		if !imagefile.ValidDimensions(width, height) {
			return false
		}
		pixels += width * height
		if pixels > imagefile.MaxPixels {
			return false
		}
		next = int(u32(b[pos:]))
		if next == 0 {
			return true
		}
	}
	return false
}

func validWebP(b []byte) bool {
	le := binary.LittleEndian
	if string(b[:4]) != "RIFF" || int(le.Uint32(b[4:])) != len(b)-8 || string(b[8:12]) != "WEBP" {
		return false
	}
	w, h := 0, 0
	data := false
	for pos, count := 12, 0; pos < len(b); count++ {
		if count >= 256 || len(b)-pos < 8 {
			return false
		}
		tag := string(b[pos : pos+4])
		n := int(le.Uint32(b[pos+4:]))
		pos += 8
		if n < 0 || n > len(b)-pos {
			return false
		}
		block := b[pos : pos+n]
		pos += n + (n & 1)
		if pos > len(b) {
			return false
		}
		width, height := 0, 0
		switch tag {
		case "VP8X":
			if count != 0 || n != 10 || block[0]&2 != 0 {
				return false
			}
			w = int(le.Uint32(block[4:])&0xffffff) + 1
			h = int(le.Uint32(block[6:])>>8) + 1
			continue
		case "VP8 ":
			if n < 10 || !bytes.Equal(block[3:6], []byte{0x9d, 0x01, 0x2a}) {
				return false
			}
			width = int(le.Uint16(block[6:]) & 0x3fff)
			height = int(le.Uint16(block[8:]) & 0x3fff)
		case "VP8L":
			if n < 5 || block[0] != 0x2f {
				return false
			}
			d := le.Uint32(block[1:])
			width = int(d&0x3fff) + 1
			height = int((d>>14)&0x3fff) + 1
		case "ANMF", "ANIM":
			return false
		default:
			continue
		}
		if data || !imagefile.ValidDimensions(width, height) || (w != 0 && (w != width || h != height)) {
			return false
		}
		data = true
	}
	return data
}
