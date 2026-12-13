// Package desktoptools handles two explicitly approved Windows dependencies.
package desktoptools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"
)

const (
	sourceURL = "https://cdn.winget.microsoft.com/cache"
	sourceID  = "Microsoft.Winget.Source_8wekyb3d8bbwe"
)

// InstallPlan binds approval to the installed WinGet executable and exact
// arguments. The repository selects the currently available package version.
type InstallPlan struct {
	Tool            string   `json:"tool"`
	PackageID       string   `json:"packageId"`
	Source          string   `json:"source"`
	SourceURL       string   `json:"sourceUrl"`
	Executable      string   `json:"executable"`
	InstallerSHA256 string   `json:"installerSha256"` // local winget.exe
	Args            []string `json:"args"`
	Digest          string   `json:"digest,omitempty"`
}

type opener func() (*os.File, error)
type runner func(context.Context, string, []string, io.Writer) error

// Plan only checks local registration, path and signature. It runs no commands.
func Plan(name string) (*InstallPlan, error) {
	p, f, err := prepare(name, openInstaller)
	if err != nil {
		return nil, err
	}
	return p, f.Close()
}

func prepare(name string, open opener) (*InstallPlan, *os.File, error) {
	p := &InstallPlan{Tool: name, Source: "winget", SourceURL: sourceURL}
	switch name {
	case "adb":
		p.PackageID = "Google.PlatformTools"
	case "tesseract":
		p.PackageID = "tesseract-ocr.tesseract"
	default:
		return nil, nil, errors.New("仅支持 adb 或 tesseract")
	}
	p.Args = []string{"install", "--id", p.PackageID, "--exact", "--source", p.Source,
		"--no-upgrade", "--silent", "--disable-interactivity",
		"--accept-package-agreements", "--accept-source-agreements"}
	f, err := open()
	if err != nil {
		return nil, nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	h := sha256.New()
	const maxSize = 256 << 20
	if n, err := io.Copy(h, io.LimitReader(f, maxSize+1)); err != nil || n == 0 || n > maxSize {
		_ = f.Close()
		return nil, nil, errors.New("无法核实本机 WinGet 文件摘要")
	}
	p.Executable, p.InstallerSHA256 = f.Name(), hex.EncodeToString(h.Sum(nil))
	data, err := json.Marshal(p)
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	sum := sha256.Sum256(data)
	p.Digest = hex.EncodeToString(sum[:])
	return p, f, nil
}

// InstallChecked reconstructs the plan instead of accepting a path or user
// arguments. Retain the read-only, no-write/no-delete handle until WinGet exits.
func InstallChecked(ctx context.Context, name, expectedDigest string) error {
	return install(ctx, name, expectedDigest, openInstaller, run)
}

func install(ctx context.Context, name, expected string, open opener, invoke runner) error {
	if len(expected) != sha256.Size*2 {
		return errors.New("需要完整的安装计划批准摘要")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p, f, err := prepare(name, open)
	if err != nil {
		return err
	}
	defer f.Close()
	if p.Digest != expected {
		return errors.New("安装计划或本机 WinGet 已变化，请重新预览并确认")
	}
	// The source name alone can refer to a custom repository. Require the
	// documented JSON for the built-in Microsoft source before installing.
	probe, stop := context.WithTimeout(ctx, 20*time.Second)
	defer stop()
	var out boundedOutput
	err = invoke(probe, p.Executable, []string{"source", "export", p.Source, "--disable-interactivity"}, &out)
	if err != nil {
		return fmt.Errorf("无法检查 WinGet 软件源，未执行安装: %w", err)
	}
	if !officialSource(out.buf.Bytes()) {
		return errors.New("未能确认 WinGet 官方源或信任级别，未执行安装")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = invoke(ctx, p.Executable, p.Args, nil); err != nil {
		return fmt.Errorf("WinGet 未确认安装成功，请检查本机软件状态后再重试: %w", err)
	}
	return nil
}

type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > (32<<10)-b.buf.Len() {
		return 0, errors.New("WinGet 源配置输出超限")
	}
	return b.buf.Write(p)
}

// https://learn.microsoft.com/windows/package-manager/winget/source#export
func officialSource(raw []byte) bool {
	var s struct {
		Name, Type, Arg, Data, Identifier string
		TrustLevel                        []string
	}
	return json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &s) == nil &&
		s.Name == "winget" && s.Type == "Microsoft.PreIndexed.Package" && s.Arg == sourceURL &&
		s.Data == sourceID && s.Identifier == sourceID && len(s.TrustLevel) == 2 &&
		slices.Contains(s.TrustLevel, "Trusted") && slices.Contains(s.TrustLevel, "StoreOrigin")
}
