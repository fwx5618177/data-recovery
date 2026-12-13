package imagefile

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckedImage(t *testing.T) {
	dir := t.TempDir()
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, 6, 5))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "image.png")
	if err := os.WriteFile(path, pngBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	v, err := Read(t.Context(), path)
	if err != nil || !bytes.Equal(v, pngBytes.Bytes()) {
		t.Fatal(err)
	}
	if _, err = Decode(t.Context(), v); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(t.Context(), dir); err == nil {
		t.Fatal("read directory as image")
	}
	pngBytes.Reset()
	if err = png.Encode(&pngBytes, image.NewGray(image.Rect(0, 0, 12001, 1))); err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(t.Context(), pngBytes.Bytes()); err == nil || ValidDimensions(9000, 9000) {
		t.Fatal("unchecked dimensions")
	}
	if err = os.Truncate(path, MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err = Read(t.Context(), path); err == nil {
		t.Fatal("oversized file")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = Read(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = Decode(ctx, v); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err = Walk(ctx, dir, true, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestRejectImageLinks(t *testing.T) {
	dir := t.TempDir()
	outer := t.TempDir()
	path := filepath.Join(outer, "outside.jpg")
	if err := os.WriteFile(path, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "linked.jpg")
	if err := os.Symlink(path, link); err != nil {
		t.Skip(err)
	}
	if _, err := Read(t.Context(), link); err == nil {
		t.Fatal("followed file symlink")
	}
	if err := os.Symlink(outer, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(t.Context(), filepath.Join(dir, "linked", "outside.jpg")); err == nil {
		t.Fatal("followed directory symlink")
	}
	visit := func(string) error { t.Fatal("unexpected visit"); return nil }
	if err := Walk(t.Context(), dir, true, visit); err == nil {
		t.Fatal("strict walk ignored unsafe paths")
	}
	if err := Walk(t.Context(), dir, false, visit); err != nil {
		t.Fatal(err)
	}
}
