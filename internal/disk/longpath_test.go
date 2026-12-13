package disk

import (
	"runtime"
	"strings"
	"testing"
)

func TestEnsureLongPath_Short(t *testing.T) {
	// 短路径不改
	got := EnsureLongPath(`C:\foo\bar.txt`)
	if got != `C:\foo\bar.txt` {
		t.Errorf("短路径被改动: %q", got)
	}
}

func TestEnsureLongPath_NoOpOnNonWindows(t *testing.T) {
	// 非 Windows 长路径也不改
	long := "/foo/" + strings.Repeat("a", 300) + ".txt"
	got := EnsureLongPath(long)
	if got != long {
		t.Errorf("非 Windows 不应改动: %q != %q", got, long)
	}
}

// Test the platform entry point on Windows and its canonical-name
// transformation with the exact same paths everywhere else.
func testWindowsLongPath(s string) string {
	if runtime.GOOS == "windows" {
		return EnsureLongPath(s)
	}
	return extendedWindowsPath(s)
}

func TestEnsureLongPath_LongLocal(t *testing.T) {
	long := `C:\` + strings.Repeat("a", 250) + `.txt`
	got := testWindowsLongPath(long)
	if !strings.HasPrefix(got, `\\?\`) {
		t.Errorf("长路径应加 \\\\?\\ 前缀: %q", got)
	}
}

func TestEnsureLongPath_LongUNC(t *testing.T) {
	long := `\\server\share\` + strings.Repeat("a", 250) + `.txt`
	got := testWindowsLongPath(long)
	if !strings.HasPrefix(got, `\\?\UNC\`) {
		t.Errorf("UNC 长路径应转 \\\\?\\UNC\\ 前缀: %q", got)
	}
}

func TestEnsureLongPath_AlreadyPrefixed(t *testing.T) {
	long := `\\?\C:\` + strings.Repeat("a", 250) + `.txt`
	got := testWindowsLongPath(long)
	if got != long {
		t.Errorf("已有前缀不应二次加: %q", got)
	}
}

func TestWindowsLongPathKeepsDeviceAndRelative(t *testing.T) {
	for _, p := range []string{`\\.\PhysicalDrive`, `relative\`, `D:relative\`} {
		long := p + strings.Repeat("d", 270)
		if testWindowsLongPath(long) != long {
			t.Fatal(p)
		}
	}
}
