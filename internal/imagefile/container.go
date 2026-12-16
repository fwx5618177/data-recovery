package imagefile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

// Container checks can reject obvious truncation. They cannot validate
// compressed pixels, proprietary RAW strips or the item references in HEIF.
func checkContainer(raw []byte, ext string) error {
	ext = strings.ToLower(strings.TrimPrefix(ext, "."))
	switch ext {
	case "heic", "heif", "avif", "cr3":
		if len(raw) < 16 || string(raw[4:8]) != "ftyp" {
			return errors.New("图片容器缺少 ftyp")
		}
		var meta, media bool
		for n := 0; len(raw) > 0; n++ {
			if n >= 65536 {
				return fmt.Errorf("%w：容器区块过多", ErrUnverified)
			}
			if len(raw) < 8 {
				return errors.New("图片容器区块截断")
			}
			size, header := uint64(binary.BigEndian.Uint32(raw)), uint64(8)
			kind := string(raw[4:8])
			switch size {
			case 0:
				size = uint64(len(raw))
			case 1:
				if len(raw) < 16 {
					return errors.New("图片容器扩展长度截断")
				}
				size, header = binary.BigEndian.Uint64(raw[8:]), 16
			}
			if size < header || size > uint64(len(raw)) {
				return errors.New("图片容器区块越界")
			}
			switch kind {
			case "ftyp":
				if n != 0 || size < header+8 || (size-header)%4 != 0 {
					return errors.New("图片容器 ftyp 异常")
				}
			case "meta", "moov":
				meta = meta || size > header
			case "mdat":
				media = media || size > header
			}
			raw = raw[size:]
		}
		if !meta {
			return errors.New("图片容器缺少元数据区块")
		}
		if !media {
			return fmt.Errorf("%w：未找到独立媒体数据区块", ErrUnverified)
		}
		if ext != "cr3" {
			return nil
		}
	case "dng", "cr2", "nef", "arw", "pef":
		if len(raw) >= 4 && (string(raw[:4]) == "II+\x00" || string(raw[:4]) == "MM\x00+") {
			return fmt.Errorf("%w：BigTIFF", ErrUnverified)
		}
		if _, _, ok := tiffDirectory(raw, false); !ok {
			return errors.New("RAW 文件头或 TIFF 目录越界")
		}
	default:
		return fmt.Errorf("%w：暂不支持 %s 原图解码", ErrUnverified, ext)
	}
	return fmt.Errorf("%w：仅检查了 %s 容器结构，未解码原图", ErrUnverified, ext)
}

func animatedPNG(raw []byte) bool {
	for pos := 8; pos+12 <= len(raw); {
		switch string(raw[pos+4 : pos+8]) {
		case "acTL":
			return true
		case "IDAT", "IEND":
			return false
		}
		n := binary.BigEndian.Uint32(raw[pos:])
		if uint64(n) > uint64(len(raw)-pos-12) {
			return false
		}
		pos += 12 + int(n)
	}
	return false
}

// Both major and compatible brands can announce an image sequence.
func sequenceBrand(raw []byte) bool {
	if len(raw) < 16 {
		return true
	}
	n := int(binary.BigEndian.Uint32(raw))
	if n < 16 || n > len(raw) {
		return true
	}
	for i := 8; i+4 <= n; i += 4 {
		if i == 12 {
			continue
		}
		switch string(raw[i : i+4]) {
		case "avis", "msf1", "hevc", "hevx", "hevm", "hevs":
			return true
		}
	}
	return false
}
