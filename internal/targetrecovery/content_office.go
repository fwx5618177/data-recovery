package targetrecovery

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"regexp"
	"strconv"
	"strings"

	"data-recovery/internal/zipstructure"
)

var (
	worksheetPath = regexp.MustCompile(`^xl/worksheets/sheet[1-9][0-9]{0,5}\.xml$`)
	slidePath     = regexp.MustCompile(`^ppt/slides/slide[1-9][0-9]{0,5}\.xml$`)
)

const (
	wordML    = "wordprocessingml"
	drawingML = "drawingml"
	slideML   = "presentationml"
	sheetML   = "spreadsheetml"
)

func officeName(n xml.Name, kind, local string) bool {
	return n.Local == local && (n.Space == "http://schemas.openxmlformats.org/"+kind+"/2006/main" ||
		n.Space == "http://purl.oclc.org/ooxml/"+kind+"/main")
}

type textEvidence struct {
	seen bool
	mask uint8
}

type officeReader struct {
	terms  contentTerms
	shared []textEvidence
	textEvidence
	tokens int
}

// Read only main body parts. There is no relationship resolver, macro runtime,
// embedded object reader, file extraction or support for external entities.
func officeText(ctx context.Context, ext string, raw []byte, terms contentTerms, budget *int64) (uint8, bool) {
	reader := bytes.NewReader(raw)
	if bytes.Count(raw, []byte("PK\x01\x02")) > 2048 || !zipstructure.ValidRange(reader, 0, reader.Size()) {
		return 0, false
	}
	z, err := zip.NewReader(reader, reader.Size())
	if err != nil || len(z.File) > 2048 {
		return 0, false
	}
	var parts []*zip.File
	var shared *zip.File
	seen := map[string]bool{}
	var expanded int64
	for _, part := range z.File {
		name := part.Name
		switch {
		case ext == "xlsx" && name == "xl/sharedStrings.xml":
			shared = part
		case ext == "docx" && name == "word/document.xml",
			ext == "xlsx" && worksheetPath.MatchString(name),
			ext == "pptx" && slidePath.MatchString(name):
			parts = append(parts, part)
		default:
			continue
		}
		if seen[name] || len(parts) > 128 || part.Flags&1 != 0 || part.UncompressedSize64 > maxBodySize || !part.Mode().IsRegular() {
			return 0, false
		}
		seen[name] = true
		expanded += int64(part.UncompressedSize64)
		if expanded > 16<<20 || expanded > *budget {
			return 0, false
		}
	}
	if len(parts) == 0 {
		return 0, false
	}
	*budget -= expanded
	o := officeReader{terms: terms}
	if shared != nil && !o.read(ctx, shared, "sst") {
		return 0, false
	}
	root := map[string]string{"xlsx": "worksheet", "docx": "document", "pptx": "sld"}[ext]
	for _, p := range parts {
		if !o.read(ctx, p, root) {
			return 0, false
		}
	}
	return o.mask, o.seen
}

func (o *officeReader) read(ctx context.Context, p *zip.File, root string) bool {
	reader, err := p.Open()
	if err != nil {
		return false
	}
	defer reader.Close()
	// Reading one byte past the declared size also forces ZIP CRC validation.
	limit := io.LimitedReader{R: reader, N: int64(p.UncompressedSize64) + 1}
	dec := xml.NewDecoder(&limit)
	ns := sheetML
	if root == "document" {
		ns = wordML
	}
	if root == "sld" {
		ns = slideML
	}
	var stack []xml.Name
	var unit strings.Builder
	var unitAt, captureAt, excludedAt int
	var formula, foundRoot bool
	var cellType string
	for {
		tok, e := dec.Token()
		if e != nil {
			return e == io.EOF && limit.N == 1 && foundRoot && len(stack) == 0
		}
		o.tokens++
		if o.tokens > 1_000_000 || ctx.Err() != nil {
			return false
		}
		depth := len(stack)
		switch v := tok.(type) {
		case xml.Directive:
			return false
		case xml.ProcInst:
			if v.Target != "xml" || foundRoot {
				return false
			}
		case xml.StartElement:
			if depth >= 64 || len(v.Attr) > 128 {
				return false
			}
			n := v.Name
			stack = append(stack, n)
			if depth == 0 {
				if foundRoot || !officeName(n, ns, root) {
					return false
				}
				foundRoot = true
				continue
			}
			if excludedAt != 0 {
				continue
			}
			switch n.Local {
			case "script", "object", "oleObj", "del", "rPh", "extLst", "instrText", "externalLink", "embeddedObject":
				excludedAt = depth
				continue
			}
			if captureAt != 0 {
				return false
			}
			switch {
			case root == "document" && officeName(n, wordML, "p") && officeName(stack[1], wordML, "body"),
				root == "sld" && officeName(n, drawingML, "p"),
				root == "sst" && officeName(n, sheetML, "si") && depth == 1,
				root == "worksheet" && depth == 3 && officeName(stack[1], sheetML, "sheetData") && officeName(stack[2], sheetML, "row") && officeName(n, sheetML, "c"):
				if unitAt != 0 {
					return false
				}
				unitAt = depth
				cellType, formula = "", false
				for _, a := range v.Attr {
					if a.Name.Space == "" && a.Name.Local == "t" {
						cellType = a.Value
					}
				}
			}
			if unitAt == 0 {
				continue
			}
			switch {
			case root == "document" && officeName(n, wordML, "t"),
				root == "sld" && officeName(n, drawingML, "t"),
				(root == "sst" || root == "worksheet" && cellType == "inlineStr") && officeName(n, sheetML, "t"),
				root == "worksheet" && cellType != "inlineStr" && officeName(n, sheetML, "v"):
				captureAt = depth
			case root == "worksheet" && officeName(n, sheetML, "f"):
				formula = true
			case n.Local == "tab" || n.Local == "br" || n.Local == "cr":
				unit.WriteByte('\n')
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(v)) > 0 {
				return false
			}
			if excludedAt == 0 && captureAt != 0 {
				if unit.Len()+len(v) > 512<<10 {
					return false
				}
				unit.Write(v)
			}
		case xml.EndElement:
			depth--
			stack = stack[:depth]
			if excludedAt != 0 {
				if depth == excludedAt {
					excludedAt = 0
				}
				continue
			}
			if depth == captureAt {
				captureAt = 0
			}
			if unitAt != 0 && depth == unitAt {
				if !formula && !o.finishUnit(root, cellType, unit.String()) {
					return false
				}
				unit.Reset()
				unitAt = 0
			}
		}
	}
}

// Unreferenced spreadsheet strings may be left over from deleted cells.
// Keep their match masks privately and count them only when a cell uses them.
func (o *officeReader) finishUnit(root, cellType, text string) bool {
	var e textEvidence
	if root == "worksheet" && cellType == "s" {
		index, err := strconv.Atoi(strings.TrimSpace(text))
		if err != nil || index < 0 || index >= len(o.shared) {
			return false
		}
		e = o.shared[index]
	} else if strings.TrimSpace(text) != "" {
		e = textEvidence{true, o.terms.hits(text)}
	}
	if root == "sst" {
		o.shared = append(o.shared, e)
	} else {
		o.seen = o.seen || e.seen
		o.mask |= e.mask
	}
	return true
}
