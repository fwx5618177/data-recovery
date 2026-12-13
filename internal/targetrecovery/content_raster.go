package targetrecovery

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	ocrPageLimit = 8
	ocrPageSide  = 1600
)

// pdftoppm -gray emits concatenated P5 images. ReadSlice bounds each line
// before parsing. Read exactly the announced bytes, including whitespace at
// either edge of the raster; never tokenize binary pixels as text.
func readRasterPages(ctx context.Context, r io.Reader, recognize func([]byte) (string, error)) (documentPages, error) {
	fail := documentPages{}
	in := bufio.NewReaderSize(r, 4096)
	result := documentPages{OCR: true}
	remaining := documentOutputLimit
	for {
		if err := ctx.Err(); err != nil {
			return fail, err
		}
		header, err := in.ReadSlice('\n')
		if err == io.EOF && len(header) == 0 && len(result.Text) > 0 {
			return result, nil
		}
		if err != nil || string(header) != "P5\n" || len(result.Text) >= ocrPageLimit {
			return fail, errDocument
		}
		line, err := in.ReadSlice('\n')
		if err != nil || len(line) > 10 {
			return fail, errDocument
		}
		dims := string(line[:len(line)-1])
		x, y, ok := strings.Cut(dims, " ")
		w, ew := strconv.Atoi(x)
		h, eh := strconv.Atoi(y)
		if !ok || ew != nil || eh != nil || w < 1 || h < 1 || w > ocrPageSide || h > ocrPageSide || x != strconv.Itoa(w) || y != strconv.Itoa(h) {
			return fail, errDocument
		}
		depth, err := in.ReadSlice('\n')
		if err != nil || string(depth) != "255\n" {
			return fail, errDocument
		}
		start := "P5\n" + dims + "\n255\n"
		frame := make([]byte, len(start)+w*h)
		copy(frame, start)
		_, err = io.ReadFull(in, frame[len(start):])
		if err != nil {
			clear(frame)
			return fail, errDocument
		}
		text, err := recognize(frame)
		// Large headings on a sparse page can become hundreds of pixels
		// tall. Retry once at half size under the original time/output limits.
		if err == nil && len(text) < 64 && max(w, h) > 1024 && min(w, h) >= 32 && ctx.Err() == nil {
			small := halfRaster(frame[len(start):], w, h)
			other, e := recognize(small)
			clear(small)
			if e != nil || len(other) > remaining || !utf8.ValidString(other) {
				clear(frame)
				return fail, errDocument
			}
			if strings.TrimSpace(text) == "" {
				text = other
			} else if other != "" && other != text {
				remaining -= len(other)
				result.Alternates = append(result.Alternates, other)
			}
		}
		clear(frame)
		if err != nil || len(text) > remaining || !utf8.ValidString(text) {
			return fail, errDocument
		}
		remaining -= len(text)
		result.Text = append(result.Text, text)
	}
}

func halfRaster(pixels []byte, w, h int) []byte {
	header := "P5\n" + strconv.Itoa(w/2) + " " + strconv.Itoa(h/2) + "\n255\n"
	out := make([]byte, len(header), len(header)+(w/2)*(h/2))
	copy(out, header)
	for y := 0; y+1 < h; y += 2 {
		for x := 0; x+1 < w; x += 2 {
			i := y*w + x
			value := (int(pixels[i]) + int(pixels[i+1]) + int(pixels[i+w]) + int(pixels[i+w+1]) + 2) / 4
			out = append(out, byte(value))
		}
	}
	return out
}

// Every page must be accounted for. A renderer that skips a page, exits
// early or emits diagnostics despite returning zero has not proved coverage.
func verifyRenderProgress(data string, pages int) bool {
	if pages < 1 || pages > ocrPageLimit || len(data) > 4096 {
		return false
	}
	lines := strings.Split(strings.TrimSpace(data), "\n")
	if len(lines) != pages {
		return false
	}
	for i, line := range lines {
		if strings.TrimSpace(line) != strconv.Itoa(i+1)+" "+strconv.Itoa(pages) {
			return false
		}
	}
	return true
}

// Read the process pipe directly, without a buffer sized for all pages.
// Wait only after draining it so a slow last OCR call cannot truncate a page.
func recognizePDF(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, logs *documentPipe, raw []byte, recognize func([]byte) (string, error)) (documentPages, error) {
	prepareDocument(cmd, raw)
	reader, err := cmd.StdoutPipe()
	if err != nil {
		return documentPages{}, errDocument
	}
	if cmd.Start() != nil {
		_ = reader.Close()
		return documentPages{}, errDocument
	}
	pages, err := readRasterPages(ctx, reader, recognize)
	if err != nil {
		cancel()
		_ = reader.Close()
	}
	renderErr := cmd.Wait()
	defer clear(logs.Bytes())
	if err != nil || renderErr != nil || ctx.Err() != nil || !verifyRenderProgress(logs.String(), len(pages.Text)) {
		return documentPages{}, errDocument
	}
	return pages, nil
}
