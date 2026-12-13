package targetrecovery

import (
	"context"
	_ "embed"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// This fixed script calls only in-memory WinRT APIs. Document data goes
// exclusively through stdin and cannot become script source or an argument.
//
//go:embed document_windows.ps1
var windowsRecognition string

func localDocument(ctx context.Context, raw []byte, pdf, ocr bool) (documentPages, error) {
	if !ocr {
		return documentPages{}, errNoDocumentHelper
	}
	system, err := windows.GetSystemDirectory()
	if err != nil || !filepath.IsAbs(system) {
		return documentPages{}, errNoDocumentHelper
	}
	base := filepath.Join(system, "WindowsPowerShell", "v1.0")
	tool := filepath.Join(base, "powershell.exe")
	info, err := os.Lstat(tool)
	if err != nil || !info.Mode().IsRegular() {
		return documentPages{}, errNoDocumentHelper
	}
	cmd := exec.CommandContext(ctx, tool, "-Mta", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", windowsRecognition)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Dir = system
	cmd.Env = []string{
		"SystemRoot=" + filepath.Dir(system), "WINDIR=" + filepath.Dir(system), "PATH=" + system,
		"PSModulePath=" + filepath.Join(base, "Modules"), "PSModuleAnalysisCachePath=NUL",
		"POWERSHELL_TELEMETRY_OPTOUT=1",
	}
	data, err := isolatedOutput(cmd, raw)
	defer clear(data)
	if err != nil {
		return documentPages{}, errDocument
	}
	return checkedWinRTResult(data, pdf, len(raw))
}
