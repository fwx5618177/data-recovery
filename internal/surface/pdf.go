package surface

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func PrintPDF(ctx context.Context, html, dst string) error {
	var browser string
	names := []string{"google-chrome", "chromium", "chromium-browser", "msedge"}
	switch runtime.GOOS {
	case "darwin":
		names = append(names, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
	case "windows":
		for _, root := range []string{`C:\Program Files`, `C:\Program Files (x86)`} {
			names = append(names, filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"), filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
		}
	}
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && filepath.IsAbs(path) {
			browser = path
			break
		}
	}
	if browser == "" {
		return errors.New("PDF 需要本机 Chrome、Chromium 或 Edge，可用 surface-report 离线补生成")
	}
	profile, err := os.MkdirTemp(filepath.Dir(dst), ".print-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(profile)
	printCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	path := filepath.ToSlash(html)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path}
	cmd := exec.CommandContext(printCtx, browser, "--headless", "--no-first-run", "--disable-background-networking", "--disable-extensions", "--no-pdf-header-footer", "--user-data-dir="+profile, "--print-to-pdf="+dst, u.String())
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("生成 PDF 失败，可在普通用户环境用 surface-report 重试: %w", err)
	}
	file, err := os.Open(dst)
	if err != nil {
		return err
	}
	defer file.Close()
	var head [5]byte
	if _, err = file.Read(head[:]); err != nil || string(head[:]) != "%PDF-" {
		return errors.New("PDF 文件无效")
	}
	return nil
}
