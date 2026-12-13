package storageplan

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestRestoreCheckedBindsArchiveAndParent(t *testing.T) {
	pass := []byte("synthetic-same-password")
	makeArchive := func(text string) []string {
		src, out := testDirs(t)
		sample(t, src[0], "report", []byte(text), true)
		inv, err := Analyze(t.Context(), src, 90)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out, 2); err != nil {
			t.Fatal(err)
		}
		if _, err = Archive(t.Context(), inv, out, pass); err != nil {
			t.Fatal(err)
		}
		return out
	}
	a := makeArchive("approved")
	b := makeArchive("replaced")
	pair := []string{a[0], a[2]}
	expected, err := Verify(t.Context(), pair, pass)
	if err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join(t.TempDir(), "local")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	dest, binding, err := PreviewDestination(filepath.Join(parent, "new"))
	if err != nil {
		t.Fatal(err)
	}
	reject := func(dirs []string, receipt *Receipt, target, seal string) {
		t.Helper()
		if got, e := RestoreChecked(t.Context(), dirs, pass, target, receipt, seal); e == nil || got != nil {
			t.Fatal("accepted changed review", got, e)
		}
		if _, e := os.Lstat(target); !os.IsNotExist(e) {
			t.Fatal("created output before checking approval", e)
		}
	}
	reject(pair, nil, dest, binding)
	reject(pair, &Receipt{}, dest, binding)
	reject(pair, expected, dest, "")
	reject(pair, expected, dest+"-other", binding)
	reject(a[:2], expected, dest, binding)
	altered := *expected
	altered.Parts = slices.Clone(expected.Parts)
	altered.Parts[0].SHA256 = "modified"
	reject(pair, &altered, dest, binding)

	// Simulate a sync client replacing both shards at their original paths
	// with a different, internally valid archive using the same password.
	var saved [][]byte
	for _, i := range []int{0, 2} {
		saved = append(saved, read(t, filepath.Join(a[i], partFile)))
		sample(t, a[i], partFile, read(t, filepath.Join(b[i], partFile)), false)
	}
	if replacement, e := Verify(t.Context(), pair, pass); e != nil || replacement.ID == expected.ID {
		t.Fatal("replacement fixture is invalid", e)
	}
	reject(pair, expected, dest, binding)
	for i, dir := range pair {
		sample(t, dir, partFile, saved[i], false)
	}

	if err = os.Rename(parent, parent+"-old"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	reject(pair, expected, dest, binding)
	dest, binding, err = PreviewDestination(dest)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(pair)
	restored, err := RestoreChecked(t.Context(), pair, pass, dest, expected, binding)
	if err != nil || !restored.matches(expected) || string(read(t, filepath.Join(dest, "source-001", "report"))) != "approved" {
		t.Fatal(restored, err)
	}
}
