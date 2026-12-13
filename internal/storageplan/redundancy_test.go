package storageplan

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestThresholdBoundToReview(t *testing.T) {
	src, out := testDirs(t)
	sample(t, src[0], "report", []byte("cold file"), true)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = PrepareOutputs(inv, out); err != nil || inv.RequiredParts != 3 {
		t.Fatal("unexpected default", err)
	}
	standard := inv.Digest
	for _, n := range []int{-1, 0, 1, 4} {
		if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out, n); err == nil || inv.Digest != standard {
			t.Fatalf("invalid threshold %d changed the review", n)
		}
	}
	if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out[:2], 2); err == nil {
		t.Fatal("redundant mode must also produce three parts")
	}
	pass := []byte("test-review-only")
	inv.RequiredParts = 2
	if _, err = Archive(t.Context(), inv, out, pass); !errors.Is(err, errChanged) {
		t.Fatal("unapproved redundancy", err)
	}
	inv.RequiredParts = 3
	if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out, 2); err != nil || inv.Digest == standard {
		t.Fatal("mode not bound to approval", err)
	}
	reviewed := inv.Digest
	if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out, 2); err != nil || reviewed != inv.Digest {
		t.Fatal("unstable redundancy review", err)
	}
	if _, err = Archive(t.Context(), inv, out[:2], pass); err == nil {
		t.Fatal("accepted two output paths")
	}
	inv.RequiredParts = 3
	if _, err = Archive(t.Context(), inv, out, pass); !errors.Is(err, errChanged) {
		t.Fatal("unapproved loss of redundancy", err)
	}
	inv.RequiredParts = 2
	if _, err = PrepareOutputs(inv, out); err != nil || inv.Digest != standard || inv.RequiredParts != 3 {
		t.Fatal("default review should reset redundancy", err)
	}
}

func TestAnyTwoPartsRoundTrip(t *testing.T) {
	src, out := testDirs(t)
	data := bytes.Repeat([]byte("x"), chunkSize+1)
	orig := sample(t, src[0], "reports/年报.xlsx", data, true)
	sample(t, src[1], "empty", nil, true)
	inv, err := Analyze(t.Context(), src, 90)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = PrepareOutputsWithThreshold(t.Context(), inv, out, 2); err != nil {
		t.Fatal(err)
	}
	pass := []byte("test-redundant-archive")
	r, err := Archive(t.Context(), inv, out, pass)
	if err != nil || r.RequiredParts != 2 || len(r.Parts) != 3 || r.Digest != inv.Digest {
		t.Fatal("missing complete receipt", r, err)
	}
	for i, p := range r.Parts {
		if p.Number != i+1 || p.Bytes != r.Parts[0].Bytes || p.Bytes < chunkSize/2 || p.Bytes > chunkSize/2+2048 {
			t.Fatal("wrong part dimensions", p)
		}
		b := read(t, p.Path)
		if !bytes.HasPrefix(b, []byte("DR3/v2")) || bytes.Contains(b, data[:256]) || bytes.Contains(b, []byte("年报")) {
			t.Fatal("unprotected data")
		}
	}
	for _, pair := range [][2]int{{0, 1}, {0, 2}, {1, 2}} {
		a, b := pair[0], pair[1]
		want := []Part{r.Parts[a], r.Parts[b]}
		got, err := Verify(t.Context(), []string{out[a], out[b]}, pass)
		if err != nil || got.ID != r.ID || got.RequiredParts != 2 || !slices.Equal(got.Parts, want) {
			t.Fatal("pair did not verify", pair, got, err)
		}
		dest := filepath.Join(t.TempDir(), "restored")
		restored, err := Restore(t.Context(), []string{out[b], out[a]}, pass, dest)
		if err != nil || restored.Digest != r.Digest || restored.RequiredParts != 2 || !slices.Equal(restored.Parts, want) {
			t.Fatal("unordered pair did not restore", pair, restored, err)
		}
		if !bytes.Equal(read(t, filepath.Join(dest, "source-001/reports/年报.xlsx")), data) ||
			len(read(t, filepath.Join(dest, "source-002/empty"))) != 0 {
			t.Fatal("different recovered file", pair)
		}
	}
	if !bytes.Equal(read(t, orig), data) {
		t.Fatal("source changed")
	}
}

func TestRejectBadRedundantParts(t *testing.T) {
	pass := []byte("test-redundant-archive")
	makeSet := func() []string {
		src, parts := testDirs(t)
		sample(t, src[0], "cold", []byte("x"), true)
		inv, err := Analyze(t.Context(), src, 90)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = PrepareOutputsWithThreshold(t.Context(), inv, parts, 2); err != nil {
			t.Fatal(err)
		}
		if _, err = Archive(t.Context(), inv, parts, pass); err != nil {
			t.Fatal(err)
		}
		return parts
	}
	out, other := makeSet(), makeSet()
	dup := t.TempDir()
	sample(t, dup, partFile, read(t, filepath.Join(out[0], partFile)), false)
	for _, set := range [][]string{out[:1], {out[0], dup}, {out[0], other[1]}, {out[0], out[1], other[2]}} {
		if got, err := Verify(t.Context(), set, pass); err == nil || got != nil {
			t.Fatal("accepted missing, duplicate or unrelated part", set)
		}
	}
	if _, err := Verify(t.Context(), out[1:], []byte("wrong-test-password")); err == nil {
		t.Fatal("accepted wrong password")
	}
	// The one-byte payload has a single padding byte immediately before
	// the four-byte length and eight-byte stripe of the end frame. A
	// changed padding byte must fail even if the GCM ciphertext is intact.
	parity := read(t, filepath.Join(out[2], partFile))
	for _, pos := range []int{len(parity) - 13, len(parity) - 1} {
		bad := bytes.Clone(parity)
		bad[pos] ^= 1
		sample(t, out[2], partFile, bad, false)
		for _, set := range [][]string{out, {out[2], out[0]}} {
			if _, err := Verify(t.Context(), set, pass); !errors.Is(err, errCorrupt) {
				t.Fatal("accepted bad parity or padding", err)
			}
		}
	}
	if _, err := Verify(t.Context(), out[:2], pass); err != nil {
		t.Fatal("rejected explicitly supplied intact pair", err)
	}
	dest := filepath.Join(t.TempDir(), "plain")
	if _, err := Restore(t.Context(), out[1:], pass, dest); !errors.Is(err, errCorrupt) {
		t.Fatal("corrupt pair restored", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("created plaintext before authentication")
	}
}

func TestLegacyArchive(t *testing.T) {
	// Captured from the pre-redundancy DR3/v1 writer with synthetic input.
	parts := []string{
		"RFIzL3YxVjLRqBPINPon+zytXZvJ1QAAAABxbDSI5jKleawEwfwypcC1BAbtXExVFwUvZABI5QZ2Jol2Z6NYKwAAANGVEPYWlW/qi64dBJk72QQrytqdZPB4UmfN9YyulA5TwQa8LYMkchIEUIX89Whctd9c2bzeARIU1MSK9zfYe656L+0fQ1MAAAASSRIx9zLMAAAAEPWOkst7",
		"RFIzL3YxVjLRqBPINPon+zytXZvJ1QEAAABxOTaRnIzGrSZSsnelFRNuIe01QFrqyNDancXG/PF20kl+EWCkXNsAAADRYOBiUP4g6ZokGjuqAhWBc5rAPtLj4GOVdTgkx9PjZPa3YmXF8d0rU9spceVqyTsoOP5zYhhPUNv/ZGg7IIOpZQQ6N10MhgAAABKvAE5TWqoAAAAQYKH9geI=",
		"RFIzL3YxVjLRqBPINPon+zytXZvJ1QIAAABxn8I4YW4Ar1ywsWf5GMfwcYeKUdkN93SxQ88bFyYHedMsDW9irY8AAADRgiT+abOmJwnt8LbRj63US3aArQpUjcmcYHef/FSE6/Rmb3EG4G+rmSw2ePuHrM7+S0VwPtrb/cpPQb0P463FTorXvbDg0gAAABInBxvUSHwAAAAQnKAQcBP3",
	}
	_, out := testDirs(t)
	for i, encoded := range parts {
		b, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		sample(t, out[i], partFile, b, false)
	}
	pass := []byte("legacy-fixture-password")
	if _, err := Verify(t.Context(), out[1:], pass); err == nil {
		t.Fatal("accepted two legacy parts")
	}
	dest := filepath.Join(t.TempDir(), "restored")
	r, err := Restore(t.Context(), out, pass, dest)
	if err != nil || r.RequiredParts != 3 || r.ID != "5632d1a813c834fa27fb3cad5d9bc9d5" ||
		string(read(t, filepath.Join(dest, "source-001", "old.txt"))) != "v1" {
		t.Fatal("legacy archive no longer readable", err)
	}
}

func TestReviewedDestination(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	path, id, err := PreviewDestination(filepath.Join(parent, "download"))
	if err != nil || id == "" {
		t.Fatal(err)
	}
	if _, err := CreateDestination(path, ""); err == nil {
		t.Fatal("empty binding accepted")
	}
	if err = os.Rename(parent, parent+"-original"); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = CreateDestination(path, id); err == nil {
		t.Fatal("replaced parent accepted")
	}
	path, id, err = PreviewDestination(path)
	if err != nil {
		t.Fatal(err)
	}
	root, err := CreateDestination(path, id)
	if err != nil {
		t.Fatal(err)
	}
	if err = root.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err = CreateDestination(path, id); err == nil {
		t.Fatal("existing directory reused")
	}
}
