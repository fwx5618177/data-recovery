package targetrecovery

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
	textunicode "golang.org/x/text/encoding/unicode"
)

func TestSearchContentSelectedOnly(t *testing.T) {
	source, report := fatFixture(t)
	b, err := os.ReadFile(source)
	must(t, err)
	for i, text := range []string{"敏感标记 营收", "敏感标记 营收 年报", "敏感标记 未删除", "敏感标记 错误年份", "敏感标记 缺少时间"} {
		body := b[(113+i)*512 : (114+i)*512]
		clear(body)
		copy(body, text)
	}
	must(t, os.WriteFile(source, b, 0600))
	q := Query{Extensions: []string{"txt"}, DeletedOnly: true, CreatedYear: 2025}
	r, err := Scan(t.Context(), source, report, q)
	must(t, err)
	ids := []string{r.Matches[0].ID, r.Matches[1].ID, r.Alternatives[0].ID}
	got, err := SearchContent(t.Context(), report, q, source, r.Digest, ids, []string{"营收", "年报"})
	must(t, err)
	if got.Digest != r.Digest || len(got.Results) != 3 || got.Matched != 2 || !slices.Equal(got.Results[0].MatchedTerms, []string{"营收", "年报"}) || got.Results[2].Status != "not_found" {
		t.Fatal(got)
	}
	raw, err := json.Marshal(got)
	must(t, err)
	if bytes.Contains(raw, []byte("敏感标记")) || bytes.Contains(raw, []byte(source)) {
		t.Fatal(string(raw))
	}
	entries, err := os.ReadDir(filepath.Dir(source))
	must(t, err)
	if len(entries) != 2 {
		t.Fatal(entries)
	}
	for _, selection := range [][]string{nil, {"*"}, {"absent"}, {ids[0], ids[0]}, make([]string, MaxContentIDs+1)} {
		if _, e := SearchContent(t.Context(), report, q, source, r.Digest, selection, []string{"年报"}); e == nil {
			t.Fatal(selection)
		}
	}
	for _, terms := range [][]string{nil, {""}, {"a", "Ａ"}, {"a\nb"}, {strings.Repeat("年", 65)}, make([]string, MaxContentTerms+1)} {
		if _, e := SearchContent(t.Context(), report, q, source, r.Digest, ids, terms); e == nil {
			t.Fatal(terms)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := SearchContent(ctx, report, q, source, r.Digest, ids, []string{"年报"}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	for _, test := range []struct{ src, pin string }{{source, "changed"}, {report, r.Digest}} {
		if _, e := SearchContent(t.Context(), report, q, test.src, test.pin, ids, []string{"年报"}); e == nil {
			t.Fatal(test)
		}
	}
	must(t, os.WriteFile(source, []byte("changed"), 0600))
	if _, e := SearchContent(t.Context(), report, q, source, r.Digest, ids, []string{"年报"}); e == nil {
		t.Fatal("source drift")
	}
}

func officeFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i < len(parts); i += 2 {
		f, e := w.Create(parts[i])
		must(t, e)
		_, e = f.Write([]byte(parts[i+1]))
		must(t, e)
	}
	must(t, w.Close())
	return b.Bytes()
}

func TestOfficeBodyExtraction(t *testing.T) {
	const doc = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>年</w:t></w:r><w:r><w:t>报</w:t></w:r><w:del><w:t>忽略</w:t></w:del></w:p><w:p><w:r><w:t>主体</w:t></w:r></w:p></w:body></w:document>`
	const slides = `<p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:txBody><a:p><a:r><a:t>年报</a:t></a:r><a:br/><a:r><a:t>主体</a:t></a:r></a:p></p:txBody></p:cSld></p:sld>`
	const sheet = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row><c t="s"><v>1</v></c><c t="inlineStr"><is><t>主体</t></is></c><c><f>忽略</f><v>忽略</v></c></row></sheetData></worksheet>`
	const ss = `<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>忽略</t></si><si><r><t>年</t></r><r><t>报</t></r></si></sst>`
	terms := contentTerms{"年报", "主体", "年报主体", "忽略"}
	for ext, raw := range map[string][]byte{
		"docx": officeFixture(t, "word/document.xml", doc, "word/_rels/document.xml.rels", "忽略", "word/vbaProject.bin", "忽略"),
		"xlsx": officeFixture(t, "xl/worksheets/sheet1.xml", sheet, "xl/sharedStrings.xml", ss, "xl/externalLinks/externalLink1.xml", "忽略"),
		"pptx": officeFixture(t, "ppt/slides/slide1.xml", slides, "ppt/notesSlides/notesSlide1.xml", "忽略"),
	} {
		budget := int64(maxExpanded)
		if mask, ok := officeText(t.Context(), ext, raw, terms, &budget); !ok || mask != 3 {
			t.Fatal(ext, mask, ok)
		}
		budget = 1
		if _, ok := officeText(t.Context(), ext, raw, terms, &budget); ok {
			t.Fatal("ignored expanded limit")
		}
	}
	for _, raw := range [][]byte{
		[]byte("not a ZIP"), officeFixture(t, "word/document.xml", "<!DOCTYPE foo>"+doc),
		officeFixture(t, "word/document.xml", doc+"<extra/>"),
		officeFixture(t, "word/document.xml", doc, "word/document.xml", doc),
		officeFixture(t, "word/document.xml", strings.Replace(doc, "主体", strings.Repeat("z", 513<<10), 1)),
		officeFixture(t, "word/document.xml", strings.Replace(doc, "主体", strings.Repeat("<x>", 70), 1)),
	} {
		budget := int64(maxExpanded)
		if _, ok := officeText(t.Context(), "docx", raw, terms, &budget); ok {
			t.Fatal("accepted invalid document")
		}
	}
}

func TestContentBudgetAndText(t *testing.T) {
	text := "经营年报,2025"
	for _, encoder := range []func(string) (string, error){
		simplifiedchinese.GBK.NewEncoder().String,
		textunicode.UTF16(textunicode.LittleEndian, textunicode.UseBOM).NewEncoder().String,
		textunicode.UTF16(textunicode.BigEndian, textunicode.UseBOM).NewEncoder().String,
	} {
		raw, err := encoder(text)
		must(t, err)
		if got, ok := decodeBody([]byte(raw)); !ok || got != text {
			t.Fatal(got, ok)
		}
	}
	if _, ok := decodeBody([]byte("a\x00b")); ok {
		t.Fatal("accepted binary")
	}
	keys := contentTerms{"年报"}
	b := contentBudget{read: int64(len(text))}
	n := 0
	preview := func(string, int) ([]byte, error) { n++; return []byte(text), nil }
	for _, tc := range []struct {
		ext  string
		size int64
		want string
	}{{"xlsm", 1, "unsupported"}, {"csv", maxBodySize + 1, "unknown"}, {"csv", int64(len(text)), "matched"}, {"txt", 3, "unknown"}} {
		got := b.inspect(t.Context(), Candidate{Size: tc.size, Extension: tc.ext}, keys, keys, preview)
		if got.Status != tc.want {
			t.Fatal(got)
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}
