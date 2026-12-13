package targetrecovery

import (
	"bytes"
	"testing"
	"unicode/utf16"
)

func legacyWide(t string) []byte {
	var out []byte
	for _, u := range utf16.Encode([]rune(t)) {
		out = oleOrder.AppendUint16(out, u)
	}
	return out
}

func compoundFixture(names []string, streams [][]byte, small bool) []byte {
	const block = 512
	raw := make([]byte, (3+len(names)*8)*block)
	copy(raw, "\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1")
	p16, p32 := oleOrder.PutUint16, oleOrder.PutUint32
	p16(raw[26:], 3)
	p16(raw[28:], 0xfffe)
	p16(raw[30:], 9)
	p16(raw[32:], 6)
	p32(raw[44:], 1)
	p32(raw[48:], 1)
	p32(raw[56:], 4096)
	p32(raw[60:], chainEnd)
	p32(raw[68:], chainEnd)
	fat := raw[block:]
	copy(fat, bytes.Repeat([]byte{255}, block))
	p32(fat, 0xfffffffd)
	p32(fat[4:], chainEnd)
	dir := raw[block*2:]
	entry := func(idx int, name string, kind byte, start uint32, size int) {
		tmp := dir[idx*128:]
		n := copy(tmp, legacyWide(name))
		p16(tmp[64:], uint16(n+2))
		tmp[66], tmp[67] = kind, 1
		p32(tmp[68:], freeEntry)
		p32(tmp[72:], freeEntry)
		p32(tmp[76:], freeEntry)
		p32(tmp[116:], start)
		oleOrder.PutUint64(tmp[120:], uint64(size))
	}
	entry(0, "Root Entry", 5, chainEnd, 0)
	p32(dir[76:], 1)
	if small {
		p32(raw[60:], 2)
		p32(raw[64:], 1)
		p32(fat[8:], chainEnd)
		p32(fat[12:], chainEnd)
		p32(dir[116:], 3)
		oleOrder.PutUint64(dir[120:], 512)
	}
	for i, s := range streams {
		if small {
			entry(i+1, names[i], 2, uint32(i*4), len(s))
			for j := 0; j < len(s); j += 64 {
				idx := i*4 + j/64
				next := uint32(idx + 1)
				if j+64 >= len(s) {
					next = chainEnd
				}
				p32(raw[3*block+idx*4:], next)
			}
			copy(raw[4*block+i*256:], s)
		} else {
			start := 2 + i*8
			entry(i+1, names[i], 2, uint32(start), 4096)
			for j := start; j < start+7; j++ {
				p32(fat[j*4:], uint32(j+1))
			}
			p32(fat[(start+7)*4:], chainEnd)
			copy(raw[(start+1)*block:], s)
		}
		if i != len(streams)-1 {
			p32(dir[(i+1)*128+72:], uint32(i+2))
		}
	}
	return raw
}

func docFixture() []byte {
	body := legacyWide("年度经营年报\x13忽略\x15")
	p16, p32 := oleOrder.PutUint16, oleOrder.PutUint32
	doc := make([]byte, 1024)
	p16(doc, 0xa5ec)
	p16(doc[2:], 0xc1)
	p16(doc[32:], 14)
	p16(doc[62:], 22)
	p16(doc[152:], 93)
	n := uint32(len(body) / 2)
	p32(doc[76:], n)
	p32(doc[422:], 21)
	copy(doc[512:], body)
	pieces := make([]byte, 21)
	pieces[0] = 2
	p32(pieces[1:], 16)
	p32(pieces[9:], n)
	p32(pieces[15:], 512)
	return compoundFixture([]string{"WordDocument", "0Table", "Macros"}, [][]byte{doc, pieces, legacyWide("忽略")}, false)
}

func xlsFixture() []byte {
	record := func(id uint16, data []byte) []byte {
		h := oleOrder.AppendUint16(nil, id)
		return append(oleOrder.AppendUint16(h, uint16(len(data))), data...)
	}
	globals := record(0x809, []byte{0, 6, 5, 0})
	sheet := make([]byte, 8)
	sst := []byte{2, 0, 0, 0, 2, 0, 0, 0, 2, 0, 1}
	sst = append(sst, legacyWide("年")...)
	cont := append([]byte{1}, legacyWide("报")...)
	cont = append(cont, 2, 0, 1)
	cont = append(cont, legacyWide("忽略")...)
	records := append(record(0xfc, sst), record(0x3c, cont)...)
	records = append(records, record(0xa, nil)...)
	oleOrder.PutUint32(sheet, uint32(len(globals)+len(records)+12))
	b := append(globals, record(0x85, sheet)...)
	b = append(b, records...)
	b = append(b, record(0x809, []byte{0, 6, 16, 0})...)
	b = append(b, record(0xfd, make([]byte, 10))...)
	b = append(b, record(0xa, nil)...)
	return compoundFixture([]string{"Workbook"}, [][]byte{b}, true)
}

func pptFixture() []byte {
	record := func(id uint16, data []byte) []byte {
		h := oleOrder.AppendUint16([]byte{0, 0}, id)
		return append(oleOrder.AppendUint32(h, uint32(len(data))), data...)
	}
	slides := record(0x3e8, record(0xff0, record(0xfa0, legacyWide("年报"))))
	slides = append(slides, record(0x3f0, record(0xfa0, legacyWide("忽略")))...)
	u := make([]byte, 20)
	oleOrder.PutUint32(u[4:], 0xe391c05f)
	oleOrder.PutUint32(u[8:], uint32(len(slides)))
	slides = append(slides, record(0xff5, make([]byte, 28))...)
	return compoundFixture([]string{"PowerPoint Document", "Current User"}, [][]byte{slides, record(0xff6, u)}, true)
}

func TestLegacySelectedText(t *testing.T) {
	for _, tc := range []struct {
		ext        string
		raw        []byte
		invalidate func([]byte)
	}{
		{"doc", docFixture(), func(b []byte) { b[3*512+11] |= 1 }},
		{"xls", xlsFixture(), func(b []byte) { b[4*512+8] = 0x2f }},
		{"ppt", pptFixture(), func(b []byte) { b[4*512+256+12] = 0 }},
	} {
		terms := contentTerms{"年报", "忽略"}
		if mask, ok := legacyText(t.Context(), tc.ext, tc.raw, terms); !ok || mask != 1 {
			t.Fatal(tc.ext, mask, ok)
		}
		tc.invalidate(tc.raw)
		if _, ok := legacyText(t.Context(), tc.ext, tc.raw, terms); ok {
			t.Fatal("accepted encrypted", tc.ext)
		}
	}
	for _, raw := range [][]byte{docFixture(), xlsFixture(), pptFixture()} {
		oleOrder.PutUint32(raw[512+4:], 1)
		if openCompound(raw) != nil {
			t.Fatal("accepted allocation cycle")
		}
	}
}
