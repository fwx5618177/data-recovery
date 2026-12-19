package disk

import (
	"encoding/binary"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// QueryDosDeviceW(NULL, ...) yields a MULTI_SZ of names in arbitrary order.
// Keep sparse drive numbers, excluding aliases, partitions and malformed names.
func physicalDriveIndices(query func([]uint16) (int, bool, error)) ([]int, error) {
	const prefix = "physicaldrive"
	for size := 4096; size <= 1<<20; size *= 2 {
		buf := make([]uint16, size)
		n, grow, err := query(buf)
		if grow {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n <= 0 || n > size || buf[n-1] != 0 {
			return nil, errors.New("设备列表被截断")
		}
		var indices []int
		for names := buf[:n]; len(names) > 0; {
			end := slices.Index(names, uint16(0))
			if end <= 0 {
				break
			}
			if end > len(prefix) && end <= len(prefix)+10 {
				item := strings.ToLower(string(utf16.Decode(names[:end])))
				if suffix, ok := strings.CutPrefix(item, prefix); ok {
					num, e := strconv.ParseUint(suffix, 10, 31)
					if e == nil && strconv.FormatUint(num, 10) == suffix {
						indices = append(indices, int(num))
					}
				}
			}
			names = names[end+1:]
		}
		slices.Sort(indices)
		return slices.Compact(indices), nil
	}
	return nil, errors.New("设备名称列表超过长度限制")
}

// STORAGE_DEVICE_DESCRIPTOR carries the media-removable bit independently of
// transport. For example, an external USB hard drive can have fixed media.
func physicalDriveMetadata(desc []byte) (string, string, bool) {
	if len(desc) < 36 {
		return "", "", false
	}
	model, _ := storageIdentity(desc)
	for _, c := range model {
		if c < 32 || c > 126 {
			model = ""
			break
		}
	}
	var bus string
	switch binary.LittleEndian.Uint32(desc[28:32]) {
	case 3:
		bus = "ATA"
	case 7:
		bus = "USB"
	case 8:
		bus = "RAID"
	case 10:
		bus = "SAS"
	case 11:
		bus = "SATA"
	case 12:
		bus = "SD"
	case 13:
		bus = "MMC"
	case 17:
		bus = "NVMe"
	}
	return model, bus, desc[10] != 0
}
