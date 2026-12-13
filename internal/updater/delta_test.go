package updater

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func testPayloadHash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func testPayloadWrite(t *testing.T, name string, b []byte) {
	t.Helper()
	if err := os.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func testPayloadRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func testPayloadAbsent(t *testing.T, name string) {
	t.Helper()
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		t.Fatalf("unexpected file %s: %v", name, err)
	}
}

// A repeatable, incompressible base with an insertion and deletion. The
// patch must actually reuse base regions, even after the offsets shift.
func deltaFixture(t *testing.T) (base, patch string, next []byte, d Delta) {
	t.Helper()
	dir := t.TempDir()
	base = filepath.Join(dir, "base")
	patch = filepath.Join(dir, "change.drdelta")
	target := filepath.Join(dir, "target")
	var data []byte
	for i := uint32(0); i < 8192; i++ {
		b := sha256.Sum256(binary.LittleEndian.AppendUint32(nil, i))
		data = append(data, b[:]...)
	}
	next = append([]byte("insert before the old file"), data[:len(data)-789]...)
	testPayloadWrite(t, base, data)
	testPayloadWrite(t, target, next)
	var err error
	d, err = GenerateDelta(t.Context(), base, target, patch)
	if err != nil {
		t.Fatal(err)
	}
	diff := testPayloadRead(t, patch)
	if d.SHA256 != testPayloadHash(diff) || d.BaseSHA256 != testPayloadHash(data) || d.SizeBytes != int64(len(diff)) || len(diff) >= len(next)/2 {
		t.Fatalf("unexpected delta %+v for %d bytes", d, len(next))
	}
	return
}

func TestPayloadDeltaRoundTrip(t *testing.T) {
	base, patch, next, d := deltaFixture(t)
	target := filepath.Join(filepath.Dir(base), "target")
	out := filepath.Join(filepath.Dir(base), "result")
	again, err := GenerateDelta(t.Context(), base, target, patch+".copy")
	if err != nil || again != d {
		t.Fatal("non-deterministic delta", err)
	}
	if err = ApplyDelta(t.Context(), base, patch, out, int64(len(next)), testPayloadHash(next)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(testPayloadRead(t, out), next) {
		t.Fatal("reconstructed file differs")
	}
	for _, existing := range []string{base, target, patch, out} {
		if _, err = GenerateDelta(t.Context(), base, target, existing); err == nil {
			t.Fatal("overwrote input")
		}
		if err = ApplyDelta(t.Context(), base, patch, existing, int64(len(next)), testPayloadHash(next)); err == nil {
			t.Fatal("overwrote output")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = GenerateDelta(ctx, base, target, out+".cancelled"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = ApplyDelta(ctx, base, patch, out+".cancelled", int64(len(next)), testPayloadHash(next)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	testPayloadAbsent(t, out+".cancelled")
}

func TestPayloadDeltaRejectsDamage(t *testing.T) {
	base, patch, next, _ := deltaFixture(t)
	diff := testPayloadRead(t, patch)
	wrong := bytes.Clone(diff)
	wrong[len(wrong)-5] ^= 1
	for name, b := range map[string][]byte{
		"truncated":     diff[:len(diff)-1],
		"trailer":       append(bytes.Clone(diff), 0),
		"second stream": append(bytes.Clone(diff), diff[80:]...),
		"bad checksum":  wrong,
		"header":        diff[:4],
	} {
		t.Run(name, func(t *testing.T) {
			bad := filepath.Join(t.TempDir(), "bad")
			testPayloadWrite(t, bad, b)
			if err := ApplyDelta(t.Context(), base, bad, bad+".out", int64(len(next)), testPayloadHash(next)); err == nil {
				t.Fatal("accepted damaged patch")
			}
			testPayloadAbsent(t, bad+".out")
		})
	}
	if err := ApplyDelta(t.Context(), base, patch, patch+".out", int64(len(next)), testPayloadHash(diff)); err == nil {
		t.Fatal("unbound output digest")
	}
	testPayloadWrite(t, base, next)
	if err := ApplyDelta(t.Context(), base, patch, patch+".out", int64(len(next)), testPayloadHash(next)); err == nil {
		t.Fatal("wrong base")
	}
	testPayloadAbsent(t, patch+".out")
}
