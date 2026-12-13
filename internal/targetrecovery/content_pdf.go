package targetrecovery

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/hex"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// Small, conservative text-only fallback for platforms without PDFKit.
// Follow the classic cross-reference table and page tree rather than scanning
// arbitrary bytes, annotations, metadata or scripts for string literals.
var (
	pdfRef    = regexp.MustCompile(`^([0-9]{1,9})\s+0\s+R\b`)
	pdfRoot   = regexp.MustCompile(`/Root\s+([0-9]{1,9})\s+0\s+R\b`)
	pdfPages  = regexp.MustCompile(`/Pages\s+([0-9]{1,9})\s+0\s+R\b`)
	pdfType   = regexp.MustCompile(`/Type\s*/(Catalog|Pages|Page)\b`)
	pdfBody   = regexp.MustCompile(`/Contents\b\s*`)
	pdfKids   = regexp.MustCompile(`/Kids\b\s*`)
	pdfLength = regexp.MustCompile(`/Length\s+([0-9]{1,9})\b`)
	pdfFlate  = regexp.MustCompile(`/Filter\s*(?:/FlateDecode\b|\[\s*/FlateDecode\s*\])`)
)

type basicPDF struct {
	objects map[string][]byte
	visited map[string]bool
	output  documentPages
	ctx     context.Context
	left    int64
}

// Bound the number of objects before constructing any maps of document data.
// Encrypted files, incremental updates and object streams require a full reader.
func portablePDF(ctx context.Context, raw []byte, budget *int64) (documentPages, error) {
	fail := documentPages{}
	if len(raw) > maxBodySize || !bytes.HasPrefix(raw, []byte("%PDF-")) {
		return fail, errDocument
	}
	tail := bytes.LastIndex(raw, []byte("startxref"))
	if tail < 0 || len(raw)-tail > 1024 {
		return fail, errDocument
	}
	footer := bytes.Fields(raw[tail:])
	if len(footer) != 3 || string(footer[2]) != "%%EOF" {
		return fail, errDocument
	}
	xref, e := strconv.Atoi(string(footer[1]))
	if e != nil || xref < 8 || xref >= tail || tail-xref > 256<<10 {
		return fail, errDocument
	}
	directory, trailer, ok := bytes.Cut(raw[xref:tail], []byte("trailer"))
	root := pdfRoot.FindSubmatch(trailer)
	if !ok || len(root) != 2 || bytes.Contains(trailer, []byte("/Encrypt")) || bytes.Contains(trailer, []byte("/Prev")) || bytes.Contains(trailer, []byte("/XRefStm")) {
		return fail, errDocument
	}
	fields := bytes.Fields(directory)
	if len(fields) < 3 || string(fields[0]) != "xref" {
		return fail, errDocument
	}
	fields = fields[1:]
	type ref struct{ id, offset int }
	var refs []ref
	for len(fields) > 0 {
		if len(fields) < 2 {
			return fail, errDocument
		}
		start, err := strconv.Atoi(string(fields[0]))
		n, e := strconv.Atoi(string(fields[1]))
		fields = fields[2:]
		if err != nil || e != nil || start < 0 || start > 999999999 || n <= 0 || n > 4096 || n > len(fields)/3 {
			return fail, errDocument
		}
		for i := 0; i < n; i++ {
			off, e1 := strconv.Atoi(string(fields[0]))
			gen, e2 := strconv.Atoi(string(fields[1]))
			status := string(fields[2])
			fields = fields[3:]
			if status == "f" {
				continue
			}
			if status != "n" || e1 != nil || e2 != nil || off < 8 || off >= xref || gen != 0 || len(refs) >= 4096 {
				return fail, errDocument
			}
			refs = append(refs, ref{start + i, off})
		}
	}
	slices.SortFunc(refs, func(a, b ref) int { return a.offset - b.offset })
	initial := min(*budget, int64(maxBodySize))
	p := basicPDF{objects: map[string][]byte{}, visited: map[string]bool{}, ctx: ctx, left: initial}
	defer func() { *budget -= initial - p.left }()
	end := xref
	for i := len(refs) - 1; i >= 0; i-- {
		r := refs[i]
		name := strconv.Itoa(r.id)
		obj := bytes.TrimSpace(raw[r.offset:end])
		header := []byte(name + " 0 obj")
		if p.objects[name] != nil || !bytes.HasPrefix(obj, header) || !bytes.HasSuffix(obj, []byte("endobj")) {
			return fail, errDocument
		}
		p.objects[name] = bytes.TrimSpace(obj[len(header) : len(obj)-6])
		end = r.offset
	}
	if !p.visit(string(root[1]), 0) || len(p.output.Text) == 0 {
		return fail, errDocument
	}
	return p.output, nil
}

func (p *basicPDF) visit(id string, depth int) bool {
	if p.visited[id] || depth > 20 || p.ctx.Err() != nil {
		return false
	}
	p.visited[id] = true
	obj := p.objects[id]
	kind := pdfType.FindSubmatch(obj)
	if len(kind) != 2 || bytes.Contains(obj, []byte("stream")) || !bytes.HasPrefix(obj, []byte("<<")) {
		return false
	}
	if depth == 0 {
		pages := pdfPages.FindSubmatch(obj)
		return string(kind[1]) == "Catalog" && len(pages) == 2 && p.visit(string(pages[1]), depth+1)
	}
	leaf := string(kind[1]) == "Page"
	field := pdfKids
	if leaf {
		if len(p.output.Text) >= 32 {
			return false
		}
		field = pdfBody
	} else if string(kind[1]) != "Pages" {
		return false
	}
	at := field.FindIndex(obj)
	if at == nil {
		return false
	}
	raw := bytes.TrimSpace(obj[at[1]:])
	list := len(raw) > 0 && raw[0] == '['
	if list {
		raw = bytes.TrimSpace(raw[1:])
	}
	var text strings.Builder
	for count := 0; count < 4096; count++ {
		m := pdfRef.FindSubmatch(raw)
		if len(m) != 2 {
			return false
		}
		child := string(m[1])
		if leaf {
			if p.visited[child] {
				return false
			}
			p.visited[child] = true
			if !p.stream(child, &text) {
				return false
			}
		} else if !list || !p.visit(child, depth+1) {
			return false
		}
		raw = bytes.TrimSpace(raw[len(m[0]):])
		if !list || len(raw) > 0 && raw[0] == ']' {
			if leaf {
				p.output.Text = append(p.output.Text, text.String())
			}
			return true
		}
	}
	return false
}

func (p *basicPDF) stream(id string, text *strings.Builder) bool {
	dict, raw, ok := bytes.Cut(p.objects[id], []byte("stream"))
	length := pdfLength.FindSubmatch(dict)
	if !ok || len(length) != 2 || !bytes.HasSuffix(bytes.TrimSpace(dict), []byte(">>")) || bytes.Contains(dict, []byte("/DecodeParms")) || bytes.Contains(dict, []byte("/F ")) {
		return false
	}
	n, e := strconv.Atoi(string(length[1]))
	raw = bytes.TrimPrefix(raw, []byte("\r"))
	if !bytes.HasPrefix(raw, []byte("\n")) {
		return false
	}
	raw = raw[1:]
	if e != nil || n > len(raw) || string(bytes.TrimSpace(raw[n:])) != "endstream" {
		return false
	}
	raw = raw[:n]
	if bytes.Contains(dict, []byte("/Filter")) {
		if !pdfFlate.Match(dict) {
			return false
		}
		r, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return false
		}
		defer r.Close()
		raw, err = io.ReadAll(io.LimitReader(r, p.left+1))
		if err != nil {
			return false
		}
	}
	if int64(len(raw)) > p.left {
		p.left = 0
		return false
	}
	p.left -= int64(len(raw))
	return pdfShowText(p.ctx, raw, text)
}

const pdfSpaces = "\x00\t\n\f\r "

// Decode an individual PDF string, including nested and escaped parentheses.
// Hex strings can carry UTF-16 text. Unknown font encodings stay unconfirmed.
func pdfString(raw []byte) (string, []byte, bool) {
	var b []byte
	if raw[0] == '<' {
		end := bytes.IndexByte(raw, '>')
		if end < 1 || end > 1<<20 {
			return "", nil, false
		}
		src := bytes.Join(bytes.Fields(raw[1:end]), nil)
		if len(src)%2 != 0 {
			src = append(src, '0')
		}
		b = make([]byte, len(src)/2)
		if _, e := hex.Decode(b, src); e != nil {
			return "", nil, false
		}
		raw = raw[end+1:]
	} else {
		depth := 1
		raw = raw[1:]
		for depth > 0 {
			if len(raw) == 0 || len(b) > 512<<10 {
				return "", nil, false
			}
			c := raw[0]
			raw = raw[1:]
			switch c {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					continue
				}
			case '\\':
				if len(raw) == 0 {
					return "", nil, false
				}
				c = raw[0]
				raw = raw[1:]
				if c >= '0' && c <= '7' {
					c -= '0'
					for range 2 {
						if len(raw) == 0 || raw[0] < '0' || raw[0] > '7' {
							break
						}
						c = c*8 + raw[0] - '0'
						raw = raw[1:]
					}
				} else if c == '\r' || c == '\n' {
					if c == '\r' {
						raw = bytes.TrimPrefix(raw, []byte("\n"))
					}
					continue
				} else if i := strings.IndexByte("nrtbf", c); i >= 0 {
					c = "\n\r\t\b\f"[i]
				}
			}
			b = append(b, c)
		}
	}
	if bytes.HasPrefix(b, []byte{0xfe, 0xff}) {
		// A PDF Unicode string starts with a big-endian BOM. The Office
		// string decoder expects UTF-16LE, so swap in our private buffer.
		for i := 2; i+1 < len(b); i += 2 {
			b[i], b[i+1] = b[i+1], b[i]
		}
		v, ok := legacyString(b[2:], true)
		return v, raw, ok
	}
	if bytes.IndexByte(b, 0) >= 0 {
		return "", nil, false
	}
	s, err := charmap.Windows1252.NewDecoder().Bytes(b)
	return string(s), raw, err == nil
}

func pdfShowText(ctx context.Context, raw []byte, out *strings.Builder) bool {
	var active, array bool
	var unit strings.Builder
	for n := 0; ; n++ {
		raw = bytes.TrimLeft(raw, pdfSpaces)
		if len(raw) == 0 {
			return !active && !array
		}
		if n > 250000 || ctx.Err() != nil {
			return false
		}
		switch raw[0] {
		case '%':
			_, raw, _ = bytes.Cut(raw, []byte("\n"))
		case '[':
			if array {
				return false
			}
			array = true
			unit.Reset()
			raw = raw[1:]
		case ']':
			if !array {
				return false
			}
			array = false
			raw = raw[1:]
		case '(', '<':
			s, tail, ok := pdfString(raw)
			if !ok {
				return false
			}
			if !array {
				unit.Reset()
			}
			if active {
				unit.WriteString(s)
			}
			raw = tail
		default:
			n := bytes.IndexAny(raw, pdfSpaces+"[](<%")
			if n < 0 {
				n = len(raw)
			}
			op := string(raw[:n])
			raw = raw[n:]
			switch op {
			case "BI":
				return false
			case "BT":
				active = true
				unit.Reset()
			case "ET":
				active = false
				unit.Reset()
			case "Tj", "TJ", "'", "\"":
				if !active || array || out.Len()+unit.Len() > documentOutputLimit {
					return false
				}
				out.WriteString(unit.String())
				out.WriteByte('\n')
				unit.Reset()
			default:
				if !array {
					unit.Reset()
				}
			}
		}
	}
}
