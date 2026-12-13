// Package ocr 提供"已恢复图片 OCR 转文本"接口。
//
// **v2.8.4 重构**：app 内嵌 tessdata_fast 的 eng + chi_sim（约 19 MB），
// 用户无需手动 `apt install tesseract-ocr-chi-sim` / `brew install tesseract-lang`。
// 其它语言用户在 OCR Modal 里点 + 按需从 tessdata_fast 官方仓库下载。
//
// tesseract 二进制本身仍依赖系统装 —— 找不到时 UI 给清晰指引（Windows / macOS / Linux 各不同）。
// v2.9 计划把 tesseract 二进制也内嵌进来做到 100% zero-install。
package ocr

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"data-recovery/internal/imagefile"
)

// ErrTesseractNotInstalled tesseract 二进制找不到时返回
var ErrTesseractNotInstalled = errors.New("tesseract 未安装；OCR 引擎不可用")

// IsAvailable 检查本机有没有 tesseract（PATH + 常见安装路径）
func IsAvailable() bool {
	_, err := FindTesseractBin()
	return err == nil
}

// Recognize 把 imagePath 的图片识别成文本。
//
// langs 是 tesseract 语言代码列表（"eng" / "chi_sim" / "jpn" / ...）。
// 5 秒超时 → 改 30 秒（OCR 大图可能慢）。
//
// 用 app 自管的 cache/tessdata（含内嵌 eng + chi_sim + 用户下载的额外语言），
// **不依赖**系统 tessdata 目录，跨发行版行为一致。
func Recognize(imagePath string, langs []string) (string, error) {
	return RecognizeContext(context.Background(), imagePath, langs)
}

// RecognizeContext verifies the image before executing Tesseract. Stdin
// avoids a second open after validation, including symlink substitutions.
func RecognizeContext(ctx context.Context, imagePath string, langs []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	bin, err := FindTesseractBin()
	if err != nil {
		return "", ErrTesseractNotInstalled
	}
	raw, err := imagefile.Read(ctx, imagePath)
	if err != nil {
		return "", err
	}
	defer clear(raw)
	if !validImage(raw) {
		return "", errors.New("图片格式不受支持、文件损坏或尺寸超过限制")
	}
	if len(langs) == 0 {
		langs = []string{"eng"}
	}
	if len(langs) > 32 {
		return "", errors.New("OCR 语言数量过多")
	}
	for _, lang := range langs {
		if !languageCode(lang) {
			return "", errors.New("OCR 语言代码无效")
		}
	}
	if err = EnsureBuiltinLangs(); err != nil {
		return "", err
	}
	dir, err := TessdataDir()
	if err != nil {
		return "", err
	}
	for _, lang := range langs {
		if !languageInstalled(filepath.Join(dir, lang+".traineddata")) {
			return "", fmt.Errorf("OCR 缺少可用的 %s 语言包", lang)
		}
	}
	child, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, bin, "stdin", "stdout", "-l", strings.Join(langs, "+"), "--tessdata-dir", dir, "--psm", "3")
	cmd.Env = append(os.Environ(), "TESSDATA_PREFIX="+dir)
	hideCmdWindow(cmd)
	return runRecognition(child, cmd, raw)
}

type limitedText struct {
	buf   bytes.Buffer
	limit int
}

func (w *limitedText) Write(p []byte) (int, error) {
	if len(p) > w.limit-w.buf.Len() {
		return 0, errors.New("OCR 输出超出限额")
	}
	return w.buf.Write(p)
}

func runRecognition(ctx context.Context, cmd *exec.Cmd, raw []byte) (string, error) {
	out, logs := &limitedText{limit: 4 << 20}, &limitedText{limit: 64 << 10}
	cmd.Stdin = bytes.NewReader(raw)
	cmd.Stdout, cmd.Stderr = out, logs
	cmd.WaitDelay = 250 * time.Millisecond
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", fmt.Errorf("调用 Tesseract 识别失败: %w", err)
	}
	// Tesseract may return success after loading only some of the languages.
	log := strings.ToLower(logs.buf.String())
	if strings.Contains(log, "failed loading language") || strings.Contains(log, "error opening data file") || strings.Contains(log, "could not be loaded") {
		return "", errors.New("调用 Tesseract 时未能载入指定的全部语言包")
	}
	if !utf8.Valid(out.buf.Bytes()) {
		return "", errors.New("识别结果的文本编码无效")
	}
	return out.buf.String(), nil
}

// SearchInImages 给一组图片 + 关键词，返回包含关键词的图片路径列表。
// 单线程实现；上层（app.go）想要并发 / 进度推送自己包 goroutine + Wails event。
func SearchInImages(imagePaths []string, keyword string, langs []string) []string {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" {
		return nil
	}
	var hits []string
	for _, p := range imagePaths {
		text, err := Recognize(p, langs)
		if err != nil {
			continue
		}
		if strings.Contains(strings.ToLower(text), keyword) {
			hits = append(hits, p)
		}
	}
	return hits
}

// SearchProgress 是 SearchInDirectory 的进度回调载荷
type SearchProgress struct {
	Current     int    `json:"current"`     // 已处理图片数（1-based）
	Total       int    `json:"total"`       // 总图片数
	CurrentFile string `json:"currentFile"` // 当前在 OCR 哪张
	HitCount    int    `json:"hitCount"`    // 累计命中数
}

// SearchInDirectory 是给前端 OCR Modal 用的"扫一个目录 / 关键词搜图"入口。
// 自己枚举 dir 下所有支持的图片格式，逐张 Recognize + match keyword，
// 通过 onProgress / onHit 回调推流式进度让 UI 更新。
//
// 不并发：tesseract 进程本身吃 CPU 多线程，再开多 goroutine 启动一堆 fork 反而抖动。
//
// ctx 取消时立刻返回（不等当前张 OCR 完成 —— 上层 cancel 一般是用户关 modal）。
func SearchInDirectory(
	ctx context.Context,
	dir, keyword string,
	langs []string,
	onProgress func(SearchProgress),
	onHit func(path string),
) ([]string, error) {
	return searchDirectory(ctx, dir, keyword, langs, onProgress, onHit, false, RecognizeContext)
}

// SearchDirectoryStrict never reports an empty match list for a failed
// image, a partial language load or an incomplete directory traversal.
func SearchDirectoryStrict(ctx context.Context, dir, keyword string, langs []string) ([]string, error) {
	return searchDirectory(ctx, dir, keyword, langs, nil, nil, true, RecognizeContext)
}

func searchDirectory(ctx context.Context, dir, keyword string, langs []string, onProgress func(SearchProgress), onHit func(string), strict bool, recognize func(context.Context, string, []string) (string, error)) ([]string, error) {
	keyword = strings.ToLower(strings.TrimSpace(keyword))
	if keyword == "" {
		return nil, errors.New("关键词为空")
	}
	var images []string
	err := imagefile.Walk(ctx, dir, strict, func(p string) error {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".png", ".jpg", ".jpeg", ".bmp", ".tif", ".tiff", ".webp":
			images = append(images, p)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("枚举图片: %w", err)
	}
	if len(images) == 0 {
		return nil, errors.New("目录下没找到任何图片（支持 .png/.jpg/.jpeg/.bmp/.tiff/.webp）")
	}
	hits := []string{}
	for i, p := range images {
		if ctx.Err() != nil {
			return hits, ctx.Err()
		}
		if onProgress != nil {
			onProgress(SearchProgress{Current: i + 1, Total: len(images), CurrentFile: p, HitCount: len(hits)})
		}
		text, e := recognize(ctx, p, langs)
		if ctx.Err() != nil {
			return hits, ctx.Err()
		}
		if e != nil {
			if strict {
				return nil, fmt.Errorf("第 %d/%d 张图片 %q 识别失败: %w", i+1, len(images), p, e)
			}
			continue
		}
		if strings.Contains(strings.ToLower(text), keyword) {
			hits = append(hits, p)
			if onHit != nil {
				onHit(p)
			}
		}
	}
	if onProgress != nil {
		onProgress(SearchProgress{Current: len(images), Total: len(images), HitCount: len(hits)})
	}
	return hits, ctx.Err()
}
