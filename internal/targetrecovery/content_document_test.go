package targetrecovery

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// Build a small classic cross-reference table. The catalog's incidental text
// and the comment in the stream must not be mistaken for page body text.
func syntheticPDF(t *testing.T, body string, flate bool, extra string, image []byte) []byte {
	t.Helper()
	stream := []byte(body)
	filter := ""
	if flate {
		var buf bytes.Buffer
		w := zlib.NewWriter(&buf)
		_, err := w.Write(stream)
		must(t, err)
		must(t, w.Close())
		stream = buf.Bytes()
		filter = "/Filter /FlateDecode"
	}
	resource := "/Font << /F1 5 0 R >>"
	object := "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"
	if image != nil {
		resource = "/XObject << /Im0 5 0 R >>"
		object = fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width 800 /Height 240 /ColorSpace /DeviceGray /BitsPerComponent 8 /Length %d >>\nstream\n%s\nendstream", len(image), image)
	}
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R /Lang (ignored) >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 800 240] /Resources << " + resource + " >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(stream), filter, stream),
		object,
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, obj := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	index := b.Len()
	b.WriteString("xref\n0 6\n0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size 6 /Root 1 0 R %s >>\nstartxref\n%d\n%%%%EOF\n", extra, index)
	return b.Bytes()
}

func TestPortablePDF(t *testing.T) {
	const text = "% (ignored)\nBT /F1 36 Tf 40 100 Td [(ANNUAL) 10 ( REPORT)] TJ <FEFF7ECF84255E7462A5> Tj ET\n"
	for _, flate := range []bool{false, true} {
		b := int64(maxExpanded)
		raw := syntheticPDF(t, text, flate, "", nil)
		got, err := portablePDF(t.Context(), raw, &b)
		if err != nil || !slices.Equal(got.Text, []string{"ANNUAL REPORT\n经营年报\n"}) || got.OCR || b != maxExpanded-int64(len(text)) {
			t.Fatal(got, err, b)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := portablePDF(ctx, raw, &b); err == nil {
			t.Fatal("cancellation")
		}
		b = 1
		if _, err := portablePDF(t.Context(), raw, &b); err == nil || b != 0 {
			t.Fatal("missing expansion limit")
		}
	}
	for _, raw := range [][]byte{
		syntheticPDF(t, text, false, "/Encrypt 7 0 R", nil),
		syntheticPDF(t, text, false, "/Prev 0", nil),
		syntheticPDF(t, "BT (bad Tj ET", false, "", nil),
		syntheticPDF(t, "BT <FEFF03> Tj ET", false, "", nil),
		syntheticPDF(t, "BI (hidden) EI", false, "", nil),
		bytes.Replace(syntheticPDF(t, text, false, "", nil), []byte("3 0 R"), []byte("2 0 R"), 1),
	} {
		b := int64(maxExpanded)
		if _, err := portablePDF(t.Context(), raw, &b); err == nil {
			t.Fatal("invalid PDF accepted")
		}
	}
}

func TestDocumentControls(t *testing.T) {
	b := contentBudget{read: maxBodies, expanded: maxExpanded, helperTime: time.Second}
	keys := contentTerms{"report"}
	for _, ext := range []string{"png", "jpg", "jpeg"} {
		if got := b.inspect(t.Context(), Candidate{Extension: ext, Size: 5}, keys, keys, nil); got.Status != "unsupported" || b.read != maxBodies {
			t.Fatal(got, b.read)
		}
	}
	b.ocr = true
	var wide bytes.Buffer
	must(t, png.Encode(&wide, image.NewGray(image.Rect(0, 0, 8193, 1))))
	for _, data := range [][]byte{[]byte("not an image"), wide.Bytes()} {
		if _, _, msg := b.searchDocument(t.Context(), "ocr", data, keys); !strings.Contains(msg, "尺寸") {
			t.Fatal(msg)
		}
	}
	b.helperTime = 0
	if _, _, msg := b.searchDocument(t.Context(), "pdf", []byte("%PDF- %%EOF"), keys); !strings.Contains(msg, "预算") {
		t.Fatal(msg)
	}
	p := new(documentPipe)
	if _, err := p.Write(make([]byte, documentOutputLimit+1)); err == nil || p.Len() != 0 {
		t.Fatal("output oversized")
	}
}

// Explicitly enabled for hosts with native OCR. The fixture is built in
// memory, with no local font files, image fixtures or user documents.
func TestNativeOfflineDocuments(t *testing.T) {
	if os.Getenv("DR_TEST_DOCUMENT_OCR") != "1" || !slices.Contains([]string{"darwin", "windows", "linux"}, runtime.GOOS) {
		t.Skip("requires an installed native OCR language")
	}
	img := image.NewGray(image.Rect(0, 0, 800, 240))
	draw.Draw(img, img.Rect, image.White, image.Point{}, draw.Src)
	// REPORT, black block letters on a white page.
	for i, letter := range [][7]byte{
		{30, 17, 17, 30, 20, 18, 17}, {31, 16, 16, 30, 16, 16, 31}, {30, 17, 17, 30, 16, 16, 16},
		{14, 17, 17, 17, 17, 17, 14}, {30, 17, 17, 30, 20, 18, 17}, {31, 4, 4, 4, 4, 4, 4},
	} {
		for y, bits := range letter {
			for x := 0; x < 5; x++ {
				if bits&(16>>x) == 0 {
					continue
				}
				r := image.Rect(0, 0, 16, 16).Add(image.Pt(80+i*112+x*16, 64+y*16))
				draw.Draw(img, r, image.NewUniform(color.Black), image.Point{}, draw.Src)
			}
		}
	}
	var pngImage bytes.Buffer
	must(t, png.Encode(&pngImage, img))
	photoPDF := syntheticPDF(t, "q 800 0 0 240 0 0 cm /Im0 Do Q", false, "", img.Pix)
	nativePDF := syntheticPDF(t, "BT /F1 72 Tf 40 100 Td (REPORT 2025) Tj ET", false, "", nil)
	for _, tc := range []struct {
		ext, method, status string
		ocr                 bool
		raw                 []byte
	}{
		{"pdf", "pdf", "matched", false, nativePDF},
		{"pdf", "pdf", "unknown", false, photoPDF},
		{"png", "ocr", "matched", true, pngImage.Bytes()},
		{"pdf", "pdf-ocr", "matched", true, photoPDF},
	} {
		b := contentBudget{ocr: tc.ocr, read: maxBodies, expanded: maxExpanded, helperTime: 10 * time.Second}
		keys := contentTerms{"report", "ignored"}
		got := b.inspect(t.Context(), Candidate{Extension: tc.ext, Size: int64(len(tc.raw))}, keys, keys, func(string, int) ([]byte, error) { return bytes.Clone(tc.raw), nil })
		if got.Method != tc.method || got.Status != tc.status || tc.status == "matched" && !slices.Equal(got.MatchedTerms, []string{"report"}) {
			t.Error(tc.method, got)
		}
	}
}

func TestCheckedWinRTResult(t *testing.T) {
	const doc = `{"kind":"pdf","inputBytes":1024,"pageCount":2,"text":["report","annual"],"ocr":true}`
	out, e := checkedWinRTResult([]byte(doc), true, 1024)
	if e != nil || !out.OCR || !slices.Equal(out.Text, []string{"report", "annual"}) {
		t.Fatal(out, e)
	}
	if _, e = checkedWinRTResult([]byte(doc), false, 1024); e == nil {
		t.Fatal("mixed input types")
	}
	if _, e = checkedWinRTResult([]byte(doc), true, 2048); e == nil {
		t.Fatal("short input")
	}
	for _, invalid := range []string{
		strings.Replace(doc, `"ocr":true`, `"ocr":false`, 1),
		strings.Replace(doc, `"annual"`, "null", 1),
		strings.Replace(doc, `"pageCount":2`, `"pageCount":1`, 1),
		strings.Replace(doc, `"kind":"pdf"`, `"kind":"image"`, 1),
		strings.Replace(doc, `"kind":"pdf"`, `"kind":"pdf","kind":"pdf"`, 1),
		doc + "\nwarning",
	} {
		if _, e = checkedWinRTResult([]byte(invalid), true, 1024); e == nil {
			t.Fatal("accepted incomplete WinRT data")
		}
	}
}
