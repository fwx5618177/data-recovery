package targetrecovery

import (
	"bytes"
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

// MS-CFB header, allocation chains and root directory. Never enumerate
// embedded storage objects, VBA storage, links or arbitrary child streams.
// https://learn.microsoft.com/openspecs/windows_protocols/ms-cfb/05060311-bfce-4b12-874d-71fd4ce63aea
const (
	chainEnd  uint32 = 0xfffffffe
	freeEntry uint32 = 0xffffffff
)

var oleOrder = binary.LittleEndian

func legacyString(data []byte, wide bool) (string, bool) {
	step := 1
	if wide {
		step = 2
	}
	if len(data)%step != 0 {
		return "", false
	}
	u := make([]uint16, len(data)/step)
	for i := range u {
		if wide {
			u[i] = oleOrder.Uint16(data[i*2:])
		} else {
			u[i] = uint16(data[i])
		}
	}
	s := string(utf16.Decode(u))
	return s, !strings.ContainsRune(s, '\ufffd')
}

type compoundFile struct {
	data, fat, mini, miniFAT []byte
	sector                   int
	entries                  map[string][]byte
}

func (c *compoundFile) block(id uint32) []byte {
	if uint64(id) >= uint64(len(c.data)/c.sector) {
		return nil
	}
	off := int(id) * c.sector
	return c.data[off : off+c.sector]
}

// A negative size is used only for the directory stream, whose size is
// unspecified in version 3. Each allocation unit may be visited only once.
func (c *compoundFile) chain(id uint32, size int, small bool) []byte {
	data, table, step := c.data, c.fat, c.sector
	if small {
		data, table, step = c.mini, c.miniFAT, 64
	}
	if size == 0 || size > len(data) {
		return nil
	}
	visited := make([]bool, len(data)/step)
	var out []byte
	for id != chainEnd {
		if uint64(id) >= uint64(len(visited)) || uint64(id) >= uint64(len(table)/4) || visited[id] || size > 0 && len(out) >= size || size < 0 && len(out) >= 2<<20 {
			return nil
		}
		visited[id] = true
		start := int(id) * step
		out = append(out, data[start:start+step]...)
		id = oleOrder.Uint32(table[int(id)*4:])
	}
	if size < 0 {
		return out
	}
	if size > len(out) {
		return nil
	}
	return out[:size]
}

func openCompound(raw []byte) *compoundFile {
	if len(raw) < 512 || len(raw) > maxBodySize || !bytes.HasPrefix(raw, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")) {
		return nil
	}
	u16, u32 := oleOrder.Uint16, oleOrder.Uint32
	version, shift := u16(raw[26:]), u16(raw[30:])
	if u16(raw[28:]) != 0xfffe || !(version == 3 && shift == 9 || version == 4 && shift == 12) || u16(raw[32:]) != 6 || u32(raw[56:]) != 4096 {
		return nil
	}
	step := 1 << shift
	if len(raw)%step != 0 || len(raw) < 2*step {
		return nil
	}
	c := &compoundFile{data: raw[step:], sector: step, entries: map[string][]byte{}}
	count := u32(raw[44:])
	// The 8 MiB input limit requires at most 128 FAT sectors and a
	// single DIFAT continuation for a conventional 512-byte sector file.
	if count == 0 || count > 128 || u32(raw[72:]) > 1 {
		return nil
	}
	ids := raw[76:512]
	if count > 109 {
		x := c.block(u32(raw[68:]))
		if len(x) != step || u32(raw[72:]) != 1 || u32(x[step-4:]) != chainEnd {
			return nil
		}
		ids = append(bytes.Clone(ids), x[:step-4]...)
	}
	fats := map[uint32]bool{}
	for i := 0; i < int(count); i++ {
		id := u32(ids[4*i:])
		block := c.block(id)
		if len(block) == 0 || fats[id] {
			return nil
		}
		fats[id] = true
		c.fat = append(c.fat, block...)
	}
	dir := c.chain(u32(raw[48:]), -1, false)
	if len(dir) < 128 || dir[66] != 5 {
		return nil
	}
	if n := u32(raw[64:]); n != 0 {
		if n > uint32(len(c.data)/step) || oleOrder.Uint64(dir[120:]) > uint64(len(c.data)) {
			return nil
		}
		c.miniFAT = c.chain(u32(raw[60:]), int(n)*step, false)
		c.mini = c.chain(u32(dir[116:]), int(oleOrder.Uint64(dir[120:])), false)
		if len(c.miniFAT) == 0 || len(c.mini) == 0 {
			return nil
		}
	}
	pending := []uint32{u32(dir[76:])}
	seen := make([]bool, len(dir)/128)
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if id == freeEntry {
			continue
		}
		if id == 0 || uint64(id) >= uint64(len(seen)) || seen[id] {
			return nil
		}
		seen[id] = true
		entry := dir[int(id)*128:][:128]
		pending = append(pending, u32(entry[68:]), u32(entry[72:]))
		if entry[66] == 1 {
			continue
		}
		n := int(u16(entry[64:]))
		if entry[66] != 2 || n < 4 || n > 64 || u16(entry[n-2:]) != 0 {
			return nil
		}
		name, ok := legacyString(entry[:n-2], true)
		if !ok || c.entries[name] != nil || name == "EncryptedPackage" || name == "EncryptionInfo" {
			return nil
		}
		c.entries[name] = entry
	}
	return c
}

func (c *compoundFile) stream(name string) []byte {
	e := c.entries[name]
	if len(e) == 0 {
		return nil
	}
	size := oleOrder.Uint64(e[120:])
	if size == 0 || size > uint64(len(c.data)) {
		return nil
	}
	return c.chain(oleOrder.Uint32(e[116:]), int(size), size < 4096)
}
