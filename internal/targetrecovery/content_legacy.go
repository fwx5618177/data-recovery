package targetrecovery

import (
	"bytes"
	"context"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

func legacyText(ctx context.Context, ext string, raw []byte, terms contentTerms) (uint8, bool) {
	c := openCompound(raw)
	if c == nil || ctx.Err() != nil {
		return 0, false
	}
	switch ext {
	case "doc":
		return wordBody(ctx, c, terms)
	case "xls":
		return workbookBody(ctx, c.stream("Workbook"), terms)
	case "ppt":
		return slideBody(ctx, c, terms)
	}
	return 0, false
}

// MS-DOC section 2.4.1. Read only the document story described by the current
// FIB/CLX. Slack, discarded pieces and other OLE streams are not evidence.
// https://learn.microsoft.com/openspecs/office_file_formats/ms-doc/01d5d8c4-cf9c-4ef9-80fd-439e763cfe01
func wordBody(ctx context.Context, c *compoundFile, terms contentTerms) (uint8, bool) {
	doc := c.stream("WordDocument")
	u16, u32 := oleOrder.Uint16, oleOrder.Uint32
	if len(doc) < 426 || u16(doc) != 0xa5ec || u16(doc[2:]) < 0xc1 || u16(doc[10:])&0x8100 != 0 || u16(doc[32:]) != 14 || u16(doc[62:]) != 22 || u16(doc[152:]) < 34 {
		return 0, false
	}
	name := "0Table"
	if u16(doc[10:])&0x200 != 0 {
		name = "1Table"
	}
	table := c.stream(name)
	chars := int(u32(doc[76:]))
	start, size := int(u32(doc[418:])), int(u32(doc[422:]))
	if chars < 1 || chars > len(doc) || size < 5 || start < 0 || start > len(table)-size {
		return 0, false
	}
	clx := table[start : start+size]
	for len(clx) >= 3 && clx[0] == 1 {
		n := 3 + int(u16(clx[1:]))
		if n > len(clx) {
			return 0, false
		}
		clx = clx[n:]
	}
	if len(clx) < 21 || clx[0] != 2 || int(u32(clx[1:])) != len(clx)-5 || (len(clx)-9)%12 != 0 {
		return 0, false
	}
	pieces := clx[5:]
	count := (len(pieces) - 4) / 12
	if count > 65536 || u32(pieces) != 0 || int(u32(pieces[4*count:])) < chars {
		return 0, false
	}
	var text strings.Builder
	for i := 0; i < count; i++ {
		from, to := int(u32(pieces[4*i:])), int(u32(pieces[4*i+4:]))
		if ctx.Err() != nil || from < 0 || to <= from {
			return 0, false
		}
		if from >= chars {
			break
		}
		n := min(to, chars) - from
		fc := u32(pieces[4*(count+1)+8*i+2:])
		off := int(fc & 0x3fffffff)
		wide := fc&0x40000000 == 0
		if wide {
			n *= 2
		} else {
			off /= 2
		}
		if off < 426 || off > len(doc)-n {
			return 0, false
		}
		part := doc[off : off+n]
		if wide {
			s, ok := legacyString(part, true)
			if !ok {
				return 0, false
			}
			text.WriteString(s)
		} else {
			s, e := charmap.Windows1252.NewDecoder().Bytes(part)
			if e != nil {
				return 0, false
			}
			text.Write(s)
		}
	}
	// Skip entire field instructions and results, including linked fields.
	var body strings.Builder
	depth := 0
	for _, r := range text.String() {
		switch r {
		case 0x13:
			depth++
			body.WriteByte('\n')
		case 0x15:
			depth--
			if depth < 0 {
				return 0, false
			}
		default:
			if depth == 0 {
				body.WriteRune(r)
			}
		}
	}
	if depth != 0 || strings.TrimSpace(body.String()) == "" {
		return 0, false
	}
	return terms.hits(body.String()), true
}

// The PowerPoint persist graph may retain obsolete slides. Limit this reader
// to single-edit, unencrypted presentations; never scan arbitrary atom bytes.
// https://learn.microsoft.com/openspecs/office_file_formats/ms-ppt/1fc22d56-28f9-4818-bd45-67c2bf721ccf
func slideBody(ctx context.Context, c *compoundFile, terms contentTerms) (uint8, bool) {
	user := c.stream("Current User")
	data := c.stream("PowerPoint Document")
	u16, u32 := oleOrder.Uint16, oleOrder.Uint32
	if len(user) < 28 || u16(user[2:]) != 0xff6 || u32(user[12:]) != 0xe391c05f {
		return 0, false
	}
	edit := int(u32(user[16:]))
	if edit < 8 || edit > len(data)-36 || u16(data[edit+2:]) != 0xff5 || u32(data[edit+4:]) != 28 || u32(data[edit+16:]) != 0 {
		return 0, false
	}
	var found textEvidence
	records := 0
	var walk func([]byte, int) bool
	walk = func(buf []byte, depth int) bool {
		if depth > 24 {
			return false
		}
		for len(buf) > 0 {
			records++
			if records > 200000 || len(buf) < 8 || ctx.Err() != nil {
				return false
			}
			flags, kind, n := u16(buf), u16(buf[2:]), int(u32(buf[4:]))
			if n < 0 || n > len(buf)-8 {
				return false
			}
			body := buf[8 : 8+n]
			buf = buf[8+n:]
			switch kind {
			case 0x3e8, 0x3ee, 0x40c, 0xf002, 0xf003, 0xf004, 0xf00d:
				if !walk(body, depth+1) {
					return false
				}
			case 0xff0: // SlideListWithText, instance 0 contains presentation slides.
				if flags>>4 == 0 && !walk(body, depth+1) {
					return false
				}
			case 0xfa0, 0xfa8: // TextCharsAtom and TextBytesAtom
				if depth == 0 || n > 512<<10 {
					return false
				}
				text, ok := legacyString(body, kind == 0xfa0)
				if !ok {
					return false
				}
				if strings.TrimSpace(text) != "" {
					found.seen = true
					found.mask |= terms.hits(text)
				}
			case 0xff5, 0x2f14:
				return false
			}
		}
		return true
	}
	returned := walk(data[:edit], 0)
	return found.mask, returned && found.seen
}

// The SST can span multiple BIFF records. Continuations inside the character
// array begin with a new width flag; formatting, phonetics and formula results
// do not contribute text.
// https://learn.microsoft.com/openspecs/office_file_formats/ms-xls/b6231b92-d32e-4626-badd-c3310a672bab
type sharedText struct{ chunks [][]byte }

func (s *sharedText) take(n int) []byte {
	for len(s.chunks) > 0 && len(s.chunks[0]) == 0 {
		s.chunks = s.chunks[1:]
	}
	if len(s.chunks) == 0 || n > len(s.chunks[0]) {
		return nil
	}
	b := s.chunks[0][:n]
	s.chunks[0] = s.chunks[0][n:]
	return b
}
func (s *sharedText) skip(n int) bool {
	for n > 0 {
		if len(s.chunks) == 0 {
			return false
		}
		m := min(n, len(s.chunks[0]))
		n -= m
		s.chunks[0] = s.chunks[0][m:]
		if len(s.chunks[0]) == 0 {
			s.chunks = s.chunks[1:]
		}
	}
	return true
}

func (s *sharedText) cell(terms contentTerms) (textEvidence, bool) {
	var empty textEvidence
	header := s.take(3)
	if header == nil || header[2]&0xf2 != 0 {
		return empty, false
	}
	n := int(oleOrder.Uint16(header))
	width := int(header[2]&1) + 1
	extra := 0
	if header[2]&8 != 0 {
		v := s.take(2)
		if v == nil {
			return empty, false
		}
		extra = 4 * int(oleOrder.Uint16(v))
	}
	if header[2]&4 != 0 {
		v := s.take(4)
		if v == nil || oleOrder.Uint32(v) > maxBodySize {
			return empty, false
		}
		extra += int(oleOrder.Uint32(v))
	}
	var text strings.Builder
	for n > 0 {
		if len(s.chunks) == 0 {
			return empty, false
		}
		if len(s.chunks[0]) == 0 {
			flag := s.take(1)
			if flag == nil || flag[0] > 1 {
				return empty, false
			}
			width = int(flag[0]) + 1
		}
		count := min(n, len(s.chunks[0])/width)
		if count == 0 {
			return empty, false
		}
		part, ok := legacyString(s.take(count*width), width == 2)
		if !ok {
			return empty, false
		}
		text.WriteString(part)
		n -= count
	}
	if !s.skip(extra) {
		return empty, false
	}
	return textEvidence{seen: strings.TrimSpace(text.String()) != "", mask: terms.hits(text.String())}, true
}

func workbookBody(ctx context.Context, b []byte, terms contentTerms) (uint8, bool) {
	u16, u32 := oleOrder.Uint16, oleOrder.Uint32
	sheets := map[int]bool{}
	var shared []textEvidence
	var out textEvidence
	var scope uint16
	for pos, records := 0, 0; pos < len(b); records++ {
		if len(b)-pos < 4 || records > 250000 || ctx.Err() != nil {
			return 0, false
		}
		id, n := u16(b[pos:]), int(u16(b[pos+2:]))
		if n > len(b)-pos-4 || n > 8224 {
			return 0, false
		}
		off := pos
		rec := b[pos+4 : pos+4+n]
		pos += 4 + n
		if off == 0 && id != 0x809 {
			return 0, false
		}
		switch id {
		case 0x809:
			if n < 4 || u16(rec) != 0x600 || scope != 0 {
				return 0, false
			}
			scope = u16(rec[2:])
			if off == 0 && scope != 5 {
				return 0, false
			}
			if scope == 0x10 && !sheets[off] {
				scope = 0xffff
			}
		case 0xa:
			scope = 0
		case 0x2f:
			return 0, false // encrypted
		case 0x85:
			if scope == 5 && n >= 8 && rec[4] == 0 && rec[5] == 0 {
				sheets[int(u32(rec))] = true
			}
		case 0xfc:
			if scope != 5 || n < 8 || shared != nil || u32(rec[4:]) > 250000 {
				return 0, false
			}
			s := sharedText{chunks: [][]byte{rec[8:]}}
			for pos <= len(b)-4 && u16(b[pos:]) == 0x3c {
				m := int(u16(b[pos+2:]))
				if m == 0 || m > 8224 || m > len(b)-pos-4 || len(s.chunks) >= 2048 {
					return 0, false
				}
				s.chunks = append(s.chunks, b[pos+4:pos+4+m])
				pos += 4 + m
			}
			shared = make([]textEvidence, int(u32(rec[4:])))
			for i := range shared {
				e, ok := s.cell(terms)
				if !ok || ctx.Err() != nil {
					return 0, false
				}
				shared[i] = e
			}
		case 0xfd, 0x204:
			if scope != 0x10 {
				continue
			}
			if n < 9 {
				return 0, false
			}
			var v textEvidence
			if id == 0xfd {
				if n != 10 || uint64(u32(rec[6:])) >= uint64(len(shared)) {
					return 0, false
				}
				v = shared[u32(rec[6:])]
			} else {
				s := sharedText{chunks: [][]byte{rec[6:]}}
				var ok bool
				v, ok = s.cell(terms)
				if !ok {
					return 0, false
				}
			}
			out.mask |= v.mask
			out.seen = out.seen || v.seen
		case 0:
			if scope == 0 && n == 0 {
				return out.mask, out.seen && len(bytes.Trim(b[pos:], "\x00")) == 0
			}
		}
	}
	return out.mask, out.seen && scope == 0
}
