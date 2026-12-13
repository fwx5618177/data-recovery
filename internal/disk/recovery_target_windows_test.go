package disk

import "testing"

func TestUNCExcludesLocalExtendedPaths(t *testing.T) {
	for path, want := range map[string]bool{
		`\\server\share`:       true,
		`\\?\UNC\server\share`: true,
		`\\?\C:\local`:         false,
		`\\.\C:`:               false,
		`\\?\Volume{12345678-1234-1234-1234-123456789abc}\`: false,
	} {
		if got := isWindowsUNCPath(path); got != want {
			t.Errorf("UNC(%q)=%t", path, got)
		}
	}
	if _, _, err := diskNumbersForSource("unmapped"); err == nil {
		t.Fatal("unmapped source device accepted")
	}
}
