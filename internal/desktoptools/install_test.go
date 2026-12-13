package desktoptools

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const source = `{"Arg":"https://cdn.winget.microsoft.com/cache","Data":"Microsoft.Winget.Source_8wekyb3d8bbwe","Explicit":false,"Identifier":"Microsoft.Winget.Source_8wekyb3d8bbwe","Name":"winget","TrustLevel":["Trusted","StoreOrigin"],"Type":"Microsoft.PreIndexed.Package"}`

// A fake installer is just an ordinary temporary text file. No test invokes
// the system package manager or tries to modify the host's source settings.
func fixture(t *testing.T, name string) (*InstallPlan, opener) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic winget.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	open := func() (*os.File, error) { return os.Open(path) }
	p, file, err := prepare(name, open)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return p, open
}

func TestApprovedCommands(t *testing.T) {
	for name, id := range map[string]string{"adb": "Google.PlatformTools", "tesseract": "tesseract-ocr.tesseract"} {
		t.Run(name, func(t *testing.T) {
			p, open := fixture(t, name)
			failure := errors.New("mock exit code 1")
			for _, want := range []error{nil, failure} {
				commands := 0
				invoke := func(ctx context.Context, path string, args []string, out io.Writer) error {
					commands++
					if _, ok := ctx.Deadline(); !ok || path != p.Executable {
						t.Fatalf("unbounded or wrong executable %q", path)
					}
					if commands == 1 {
						if !slices.Equal(args, []string{"source", "export", "winget", "--disable-interactivity"}) {
							t.Fatalf("unexpected preflight %v", args)
						}
						_, err := io.WriteString(out, source)
						return err
					}
					expected := []string{"install", "--id", id, "--exact", "--source", "winget",
						"--no-upgrade", "--silent", "--disable-interactivity",
						"--accept-package-agreements", "--accept-source-agreements"}
					if !slices.Equal(args, expected) || !slices.Equal(args, p.Args) || out != nil {
						t.Fatalf("unexpected install args %v", args)
					}
					return want
				}
				if err := install(t.Context(), name, p.Digest, open, invoke); !errors.Is(err, want) || commands != 2 {
					t.Fatalf("calls=%d err=%v expected=%v", commands, err, want)
				}
			}
		})
	}
}

func TestRefuseInvalidPlans(t *testing.T) {
	for _, bad := range []string{"", "ADB", "adb --source test", "Google.PlatformTools", "tesseract.exe"} {
		if _, err := Plan(bad); err == nil {
			t.Fatal("allowed arbitrary package", bad)
		}
	}
	if runtime.GOOS != "windows" {
		if _, err := Plan("adb"); err == nil {
			t.Fatal("accepted non-Windows installation")
		}
	}
	p, open := fixture(t, "adb")
	deny := func(context.Context, string, []string, io.Writer) error {
		t.Fatal("command invoked without a matching plan")
		return nil
	}
	for _, tc := range []struct{ name, digest string }{
		{"adb", ""}, {"adb", strings.Repeat("0", 64)}, {"tesseract", p.Digest},
	} {
		if err := install(t.Context(), tc.name, tc.digest, open, deny); err == nil {
			t.Fatal("accepted wrong plan")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := install(ctx, "adb", p.Digest, open, deny); !errors.Is(err, context.Canceled) {
		t.Fatal("ignored cancellation", err)
	}
	if err := os.WriteFile(p.Executable, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := install(t.Context(), "adb", p.Digest, open, deny); err == nil {
		t.Fatal("accepted changed WinGet")
	}
}

func TestRefuseUntrustedSource(t *testing.T) {
	p, open := fixture(t, "adb")
	for _, raw := range []string{
		"", source + source, strings.Replace(source, sourceURL, "https://other.invalid/", 1),
		strings.Replace(source, sourceID, "untrusted", 1), strings.Replace(source, "StoreOrigin", "other", 1),
		strings.Replace(source, "Microsoft.PreIndexed.Package", "Microsoft.Rest", 1), strings.Repeat(" ", 33<<10) + source,
	} {
		commands := 0
		check := func(ctx context.Context, path string, args []string, out io.Writer) error {
			commands++
			if args[0] != "source" {
				t.Fatal("installation should not run")
			}
			_, err := io.Copy(out, bytes.NewBufferString(raw))
			return err
		}
		if err := install(t.Context(), "adb", p.Digest, open, check); err == nil || commands != 1 {
			t.Fatal("did not reject an unknown or incomplete source")
		}
	}
}
