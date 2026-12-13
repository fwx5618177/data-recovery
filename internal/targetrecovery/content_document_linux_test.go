package targetrecovery

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLinuxOCRIsolation(t *testing.T) {
	t.Setenv("TESSERACT_BIN", "/tmp/fake")
	for _, missing := range []string{linuxSandbox, linuxLimits, linuxTesseract, "/usr/lib", ".traineddata"} {
		args, err := linuxSandboxArgs(func(p string, _, _ bool) bool { return !strings.HasSuffix(p, missing) }, false)
		if !errors.Is(err, errNoDocumentHelper) || args != nil {
			t.Fatal(missing, args, err)
		}
	}
	args, err := linuxSandboxArgs(func(p string, _, _ bool) bool { return !strings.HasPrefix(p, "/lib") }, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"--unshare-user", "--unshare-net", "--unshare-pid", "--cap-drop", "--clearenv", "--die-with-parent", "--remount-ro", "--cpu=8", "--as=805306368", "--fsize=0", "--core=0", "chi_sim+eng", "stdin", "stdout"} {
		if !slices.Contains(args, v) {
			t.Fatal("missing", v)
		}
	}
	for _, v := range []string{"--bind", "--share-net", "--dev-bind", "--proc", "/proc", "/tmp/fake", "/tmp", "/home", "/etc", "/usr", "/usr/bin"} {
		if slices.Contains(args, v) {
			t.Fatal("unsafe", v)
		}
	}
	dir := t.TempDir()
	link := filepath.Join(dir, "helper")
	if err = os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	if systemComponent(link, true, false) {
		t.Fatal("symlink accepted")
	}
	for _, pdf := range []bool{true, false} {
		if _, e := localDocument(t.Context(), nil, pdf, false); !errors.Is(e, errNoDocumentHelper) {
			t.Fatal(e)
		}
	}
	if _, e := linuxSandboxArgs(func(p string, _, _ bool) bool { return p != linuxRenderer }, true); !errors.Is(e, errNoDocumentHelper) {
		t.Fatal("renderer absence ignored")
	}
	render, e := linuxSandboxArgs(func(string, bool, bool) bool { return true }, true)
	if e != nil {
		t.Fatal(e)
	}
	for _, flag := range []string{"--unshare-net", "--cap-drop", "--remount-ro", "--cpu=8", "--core=0", "--fsize=0", linuxRenderer, "-gray", "-progress", "-hide-annotations", "9", "1600"} {
		if !slices.Contains(render, flag) {
			t.Fatal(flag)
		}
	}
	if render[len(render)-1] != "-" || slices.Contains(render, "--bind") || slices.Contains(render, linuxTesseract) || slices.Contains(args, linuxRenderer) {
		t.Fatal("unexpected exposure across reader boundaries")
	}
}
