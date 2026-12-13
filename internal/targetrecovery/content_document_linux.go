package targetrecovery

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	linuxSandbox   = "/usr/bin/bwrap"
	linuxLimits    = "/usr/bin/prlimit"
	linuxTesseract = "/usr/bin/tesseract"
	linuxRenderer  = "/usr/bin/pdftoppm"
)

// No PATH, TESSERACT_BIN, home cache or working-directory lookup. Only
// root-owned package files and their non-writable parents may enter the jail.
func systemComponent(path string, dir, executable bool) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	for {
		s, e := os.Lstat(path)
		if e != nil || s.Mode().Perm()&0022 != 0 || (dir && !s.IsDir()) || (!dir && !s.Mode().IsRegular()) || executable && s.Mode().Perm()&0111 == 0 {
			return false
		}
		stat, ok := s.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != 0 {
			return false
		}
		if path == "/" {
			return true
		}
		path, dir, executable = filepath.Dir(path), true, false
	}
}

// https://manpages.debian.org/bookworm/bubblewrap/bwrap.1.en.html
// Bubblewrap starts with an empty root. Do not expose /home, /proc, /dev,
// /tmp, general /etc, PATH executables, or user-selected directories. Namespace
// setup and prlimit are mandatory, with no fallback to direct execution.
func linuxSandboxArgs(trusted func(string, bool, bool) bool, render bool) ([]string, error) {
	binary := linuxTesseract
	if render {
		binary = linuxRenderer
	}
	for _, bin := range []string{linuxSandbox, linuxLimits, binary} {
		if !trusted(bin, false, true) {
			return nil, errNoDocumentHelper
		}
	}
	args := []string{"--unshare-user", "--unshare-net", "--unshare-ipc", "--unshare-pid", "--unshare-uts",
		"--new-session", "--die-with-parent", "--cap-drop", "ALL", "--clearenv",
		"--setenv", "LC_ALL", "C", "--setenv", "OMP_THREAD_LIMIT", "1",
		"--ro-bind", linuxLimits, linuxLimits, "--ro-bind", binary, binary}
	if !trusted("/usr/lib", true, false) {
		return nil, errNoDocumentHelper
	}
	args = append(args, "--ro-bind", "/usr/lib", "/usr/lib")
	// Preserve both merged-/usr distributions and legacy library paths.
	for _, lib := range []string{"/usr/lib64", "/lib", "/lib64"} {
		if trusted(lib, true, false) {
			args = append(args, "--ro-bind", lib, lib)
		} else if lib != "/usr/lib64" && trusted("/usr"+lib, true, false) {
			args = append(args, "--symlink", "usr"+lib, lib)
		}
	}
	run := []string{"--chdir", "/", "--remount-ro", "/", "--", linuxLimits,
		"--as=805306368", "--cpu=8", "--core=0", "--fsize=0", "--", binary}
	if render {
		// Poppler may need fonts and CMaps even on scanned mixed pages.
		for _, dir := range []string{"/etc/fonts", "/usr/share/fontconfig", "/usr/share/fonts", "/usr/share/poppler", "/var/cache/fontconfig"} {
			if trusted(dir, true, false) {
				args = append(args, "--ro-bind", dir, dir)
			}
		}
		// Request an extra page so an overlong document cannot appear complete.
		args = append(args, run...)
		return append(args, "-f", "1", "-l", strconv.Itoa(ocrPageLimit+1), "-scale-to", strconv.Itoa(ocrPageSide), "-hide-annotations", "-gray", "-progress", "-"), nil
	}
	var langs []string
	for _, lang := range []string{"chi_sim", "eng"} {
		file := lang + ".traineddata"
		for _, dir := range []string{"/usr/share/tesseract-ocr/5/tessdata", "/usr/share/tesseract-ocr/4.00/tessdata", "/usr/share/tesseract/tessdata", "/usr/share/tessdata"} {
			model := filepath.Join(dir, file)
			if trusted(model, false, false) {
				args = append(args, "--ro-bind", model, "/models/"+file)
				langs = append(langs, lang)
				break
			}
		}
	}
	if len(langs) == 0 {
		return nil, errNoDocumentHelper
	}
	args = append(args, run...)
	return append(args, "stdin", "stdout", "-l", strings.Join(langs, "+"), "--tessdata-dir", "/models", "--psm", "3"), nil
}

func linuxDocumentCommand(ctx context.Context, args []string, logs *documentPipe) *exec.Cmd {
	cmd := exec.CommandContext(ctx, linuxSandbox, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	cmd.Stderr = struct{ io.Writer }{logs}
	return cmd
}

func linuxReadImage(ctx context.Context, args []string, raw []byte) (string, error) {
	logs := new(documentPipe)
	cmd := linuxDocumentCommand(ctx, args, logs)
	data, err := isolatedOutput(cmd, raw)
	defer clear(logs.Bytes())
	defer clear(data)
	status := strings.ToLower(logs.String())
	if err != nil || strings.Contains(status, "failed loading language") || strings.Contains(status, "error opening data file") || strings.Contains(status, "error in ") || strings.Contains(status, "error during processing") {
		return "", errDocument
	}
	return string(data), nil
}

func localDocument(ctx context.Context, raw []byte, pdf, ocr bool) (documentPages, error) {
	if !ocr {
		return documentPages{}, errNoDocumentHelper
	}
	args, err := linuxSandboxArgs(systemComponent, false)
	if err != nil {
		return documentPages{}, err
	}
	if !pdf {
		text, err := linuxReadImage(ctx, args, raw)
		if err != nil {
			return documentPages{}, err
		}
		return documentPages{OCR: true, Text: []string{text}}, nil
	}
	if bytes.Contains(raw, []byte("/Encrypt")) {
		return documentPages{}, errDocument
	}
	render, err := linuxSandboxArgs(systemComponent, true)
	if err != nil {
		return documentPages{}, err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	logs := new(documentPipe)
	cmd := linuxDocumentCommand(child, render, logs)
	return recognizePDF(child, cancel, cmd, logs, raw, func(image []byte) (string, error) {
		return linuxReadImage(child, args, image)
	})
}
