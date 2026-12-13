package targetrecovery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

const tinyRaster = "P5\n2 2\n255\n\x20\n\x00\xff"

func TestSparseLargeRasterSecondPass(t *testing.T) {
	input := "P5\n1201 33\n255\n" + strings.Repeat("abcd", 1201*33/4) + "x"
	calls := 0
	result, e := readRasterPages(t.Context(), strings.NewReader(input), func(b []byte) (string, error) {
		calls++
		if calls == 1 {
			return "REPOR", nil
		}
		if !bytes.HasPrefix(b, []byte("P5\n600 16\n255\n")) || len(b) != len("P5\n600 16\n255\n")+600*16 {
			t.Fatal("invalid half raster")
		}
		return "REPORT", nil
	})
	if e != nil || calls != 2 || !slices.Equal(result.Text, []string{"REPOR"}) || !slices.Equal(result.Alternates, []string{"REPORT"}) {
		t.Fatal(result, e, calls)
	}
	if got := string(halfRaster([]byte{1, 2, 3, 4, 5, 6, 7, 8}, 4, 2)); got != "P5\n2 1\n255\n\x04\x06" {
		t.Fatal("unexpected pixels", got)
	}
}

func TestReadRasterPages(t *testing.T) {
	check := func(b []byte) (string, error) {
		if string(b) != tinyRaster {
			t.Fatal("corrupted raster input")
		}
		return "annual report", nil
	}
	got, err := readRasterPages(t.Context(), strings.NewReader(tinyRaster+tinyRaster), check)
	if err != nil || !got.OCR || !slices.Equal(got.Text, []string{"annual report", "annual report"}) {
		t.Fatal(got, err)
	}
	for _, s := range []string{"", "bad", "P5\n1 1\n0\nA", "P5\n1601 40\n255\n", "P5\n-1 10\n255\n", tinyRaster + "x", tinyRaster[:len(tinyRaster)-1], strings.Repeat(tinyRaster, 9), strings.Repeat("X", 5000)} {
		if result, e := readRasterPages(t.Context(), strings.NewReader(s), check); e == nil || len(result.Text) > 0 {
			t.Fatal("accepted incomplete pages")
		}
	}
	for _, text := range []string{"\xff", strings.Repeat("x", documentOutputLimit/2+1)} {
		if _, e := readRasterPages(t.Context(), strings.NewReader(tinyRaster+tinyRaster), func([]byte) (string, error) { return text, nil }); e == nil {
			t.Fatal("invalid OCR output")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := readRasterPages(ctx, strings.NewReader(tinyRaster), check); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if !verifyRenderProgress("1 2 \n2 2 \n", 2) || verifyRenderProgress("1 2\n", 1) || verifyRenderProgress("1 2\n1 2\n", 2) || verifyRenderProgress("warning\n1 1\n", 1) {
		t.Fatal("progress mismatch")
	}
}

// A synthetic renderer writes directly to its inherited pipes. Check that a
// bad page, inaccurate progress or terminal failure invalidates all evidence.
func TestRasterPipe(t *testing.T) {
	if len(os.Args) > 2 && os.Args[len(os.Args)-2] == "--test-render" {
		input, _ := io.ReadAll(os.Stdin)
		if !bytes.Equal(input, []byte("fake pdf")) {
			os.Exit(4)
		}
		which := os.Args[len(os.Args)-1]
		fmt.Fprint(os.Stderr, "1 2 \n2 2 \n")
		fmt.Print(tinyRaster + tinyRaster)
		switch which {
		case "warning":
			fmt.Fprintln(os.Stderr, "bad file")
		case "exit":
			os.Exit(2)
		case "large":
			fmt.Print(strings.Repeat("z", 4096*1024))
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	must(t, err)
	for _, action := range []string{"ok", "warning", "exit", "large", "ocr-error"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestRasterPipe$", "--", "--test-render", action)
			logs := new(documentPipe)
			cmd.Stderr = struct{ io.Writer }{logs}
			got, e := recognizePDF(ctx, cancel, cmd, logs, []byte("fake pdf"), func(b []byte) (string, error) {
				if action == "ocr-error" {
					return "", errDocument
				}
				return "found", nil
			})
			if action == "ok" {
				if e != nil || len(got.Text) != 2 {
					t.Fatal(got, e)
				}
			} else if e == nil || len(got.Text) > 0 {
				t.Fatal("partial raster accepted", got, e)
			}
		})
	}
}
