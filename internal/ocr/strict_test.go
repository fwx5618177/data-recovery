package ocr

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDirectorySearchStrict(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "a.png")
	for _, name := range []string{good, filepath.Join(dir, "b.jpg")} {
		if err := os.WriteFile(name, []byte("mock"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	failure := errors.New("unreadable")
	read := func(_ context.Context, p string, _ []string) (string, error) {
		if p == good {
			return "Quarter report", nil
		}
		return "", failure
	}
	if hits, e := searchDirectory(t.Context(), dir, "REPORT", nil, nil, nil, true, read); !errors.Is(e, failure) || hits != nil {
		t.Fatal(hits, e)
	}
	if hits, e := searchDirectory(t.Context(), dir, "REPORT", nil, nil, nil, false, read); e != nil || !slices.Equal(hits, []string{good}) {
		t.Fatal(hits, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := SearchDirectoryStrict(ctx, dir, "report", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := RecognizeContext(ctx, good, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestImageFormatGuards(t *testing.T) {
	for _, width := range []int{100, 12001} {
		var p bytes.Buffer
		if err := png.Encode(&p, image.NewGray(image.Rect(0, 0, width, 1))); err != nil {
			t.Fatal(err)
		}
		le := binary.LittleEndian
		bmp := make([]byte, 54)
		copy(bmp, "BM")
		le.PutUint32(bmp[14:], 40)
		le.PutUint32(bmp[18:], uint32(width))
		le.PutUint32(bmp[22:], 1)
		le.PutUint16(bmp[26:], 1)
		tif := make([]byte, 38)
		copy(tif, "II*\x00\x08\x00\x00\x00\x02\x00")
		for i, n := range []int{width, 1} {
			part := tif[10+12*i:]
			le.PutUint16(part, uint16(256+i))
			le.PutUint16(part[2:], 4)
			le.PutUint32(part[4:], 1)
			le.PutUint32(part[8:], uint32(n))
		}
		webp := make([]byte, 26)
		copy(webp, "RIFF\x12\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f")
		le.PutUint32(webp[21:], uint32(width-1))
		for _, raw := range [][]byte{p.Bytes(), bmp, tif, webp} {
			if validImage(raw) != (width == 100) {
				t.Errorf("bad dimension check for %x, width %d", raw[:8], width)
			}
			for n := 0; n < 12; n++ {
				if validImage(raw[:n]) {
					t.Fatal("short header")
				}
			}
		}
		le.PutUint32(tif[34:], 8)
		if validImage(tif) {
			t.Fatal("cyclic TIFF")
		}
	}
	if validImage([]byte("/unrelated/secret.png\n")) {
		t.Fatal("text list interpreted as image")
	}
}

func TestSafeLanguageCache(t *testing.T) {
	if !HasEmbeddedLang("ENG") {
		t.Fatal("case variant bypassed builtin language protection")
	}
	for _, code := range []string{"../unsafe", "x/y", "a\\b", "eng+jpn", "-help", "."} {
		if languageCode(code) || DeleteLanguage(code) == nil || DownloadLanguage(t.Context(), code) == nil {
			t.Fatal(code)
		}
		if _, e := LanguageSHA256(code); e == nil {
			t.Fatal(code)
		}
	}
	dir := t.TempDir()
	model := filepath.Join(dir, "example.traineddata")
	if err := storeCache(model, strings.NewReader("initial"), 3); err != nil {
		t.Fatal(err)
	}
	if err := storeCache(model, strings.NewReader("?"), 3); err == nil {
		t.Fatal("short write accepted")
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(model, link); err != nil {
		t.Skip(err)
	}
	if err := storeCache(link, strings.NewReader("replacement"), 3); err == nil {
		t.Fatal("replaced symlink")
	}
	if b, err := os.ReadFile(model); err != nil || string(b) != "initial" {
		t.Fatal(err)
	}
}

func TestRecognitionSubprocess(t *testing.T) {
	if len(os.Args) > 2 && os.Args[len(os.Args)-2] == "--fake-recognition" {
		switch os.Args[len(os.Args)-1] {
		case "wait":
			time.Sleep(10 * time.Second)
		case "warning":
			fmt.Fprintln(os.Stderr, "Failed loading language eng")
		case "text":
			b, _ := io.ReadAll(os.Stdin)
			if string(b) != "source" {
				os.Exit(2)
			}
			fmt.Print("年度报告")
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	call := func(ctx context.Context, mode string) (string, error) {
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRecognitionSubprocess$", "--", "--fake-recognition", mode)
		return runRecognition(ctx, cmd, []byte("source"))
	}
	if txt, e := call(t.Context(), "text"); e != nil || txt != "年度报告" {
		t.Fatal(txt, e)
	}
	if _, e := call(t.Context(), "warning"); e == nil {
		t.Fatal("partial OCR silently passed")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, e := call(ctx, "wait"); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatal(e)
	}
}
