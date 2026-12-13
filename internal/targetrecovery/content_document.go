package targetrecovery

import (
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"data-recovery/internal/strictjson"
)

var (
	errNoDocumentHelper = errors.New("本机无可用的隔离文档解析组件")
	errDocument         = errors.New("文档加密、无法识别或超过解析限额")
)

type documentPages struct {
	Text       []string `json:"text"`
	Alternates []string `json:"-"`
	OCR        bool     `json:"ocr"`
}

// A successful PowerShell exit alone is insufficient. Check what the WinRT
// layer actually read and rendered, including the complete page inventory.
func checkedWinRTResult(data []byte, pdf bool, size int) (documentPages, error) {
	var kind string
	var count, n int
	var ocr bool
	var text []*string
	if !strictjson.Object(data, map[string]any{"kind": &kind, "inputBytes": &n, "pageCount": &count, "text": &text, "ocr": &ocr}) ||
		!ocr || n != size || n < 5 || n > maxBodySize || count < 1 || count > ocrPageLimit || count != len(text) ||
		pdf && kind != "pdf" || !pdf && (kind != "image" || count != 1) {
		return documentPages{}, errDocument
	}
	out := documentPages{OCR: true}
	for _, line := range text {
		if line == nil || strings.ContainsRune(*line, utf8.RuneError) {
			return documentPages{}, errDocument
		}
		out.Text = append(out.Text, *line)
	}
	return out, nil
}

func (b *contentBudget) searchDocument(ctx context.Context, method string, raw []byte, keys contentTerms) (uint8, string, string) {
	pdf := method == "pdf"
	if pdf {
		if !bytes.HasPrefix(raw, []byte("%PDF-")) || !bytes.Contains(raw, []byte("%%EOF")) {
			return 0, method, "PDF 文件不完整"
		}
	} else {
		if !b.ocr {
			return 0, method, "未开启 OCR"
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
		if err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 12_000_000 {
			return 0, method, "图片格式不支持、尺寸过大或数据损坏"
		}
	}
	if b.helperTime <= 0 {
		return 0, method, "本次文档解析时间预算已用完"
	}
	start := time.Now()
	defer func() { b.helperTime -= time.Since(start) }()
	child, cancel := context.WithTimeout(ctx, min(b.helperTime, 10*time.Second))
	defer cancel()
	pages, err := localDocument(child, raw, pdf, b.ocr)
	if child.Err() != nil {
		return 0, method, "本机文档处理超时或已取消"
	}
	if errors.Is(err, errNoDocumentHelper) && pdf {
		pages, err = portablePDF(child, raw, &b.expanded)
	}
	if errors.Is(err, errNoDocumentHelper) {
		return 0, method, "本机没有可用的隔离 OCR 或文档组件"
	}
	if err != nil || len(pages.Text) == 0 || len(pages.Text) > 32 || pages.OCR && !b.ocr {
		return 0, method, "文档加密、无法解析、隔离组件失败或超过限额"
	}
	if pdf && pages.OCR {
		method = "pdf-ocr"
	}
	var mask uint8
	missing := false
	for _, page := range pages.Text {
		if strings.TrimSpace(page) == "" || !utf8.ValidString(page) {
			missing = true
			continue
		}
		mask |= keys.hits(page)
	}
	for _, text := range pages.Alternates {
		mask |= keys.hits(text)
	}
	if missing && mask == 0 {
		if pdf && !b.ocr {
			return 0, method, "部分页面没有可提取文字，可另行开启本机 OCR"
		}
		return 0, method, "部分页面未能识别出文字"
	}
	return mask, method, ""
}

const documentOutputLimit = 2 << 20

type documentPipe struct{ bytes.Buffer }

func (p *documentPipe) Write(b []byte) (int, error) {
	if len(b) > documentOutputLimit-p.Len() {
		return 0, errDocument
	}
	return p.Buffer.Write(b)
}

// Input bytes go only to the helper's stdin. No path, keyword or candidate ID
// is passed. The process receives neither proxy settings nor user preferences.
func isolatedOutput(cmd *exec.Cmd, raw []byte) ([]byte, error) {
	prepareDocument(cmd, raw)
	out := new(documentPipe)
	cmd.Stdout = struct{ io.Writer }{out}
	if err := cmd.Run(); err != nil {
		clear(out.Bytes())
		return nil, errDocument
	}
	return out.Bytes(), nil
}

func prepareDocument(cmd *exec.Cmd, raw []byte) {
	if cmd.Env == nil {
		cmd.Dir = "/"
		cmd.Env = []string{"HOME=/nonexistent", "TMPDIR=/nonexistent", "PATH=/usr/bin:/bin", "LC_ALL=C"}
	}
	cmd.Stdin = bytes.NewReader(raw)
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	cmd.WaitDelay = 250 * time.Millisecond
}
