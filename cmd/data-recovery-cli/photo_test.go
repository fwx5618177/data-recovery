package main

import (
	"bytes"
	"data-recovery/internal/recovery"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
)

func TestPhotoRepairApproval(t *testing.T) {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 18, 9)), nil); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "pic.jpg")
	out := filepath.Join(t.TempDir(), "copies")
	data := b.Bytes()[:b.Len()-2]
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"photo-repair", "--image", src, "--output", out}
	plan, err := localCommand(args)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("preview modified destination")
	}
	if err := os.WriteFile(src, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := localCommand(append(args, "--approve", plan.(object)["approval"].(string))); err == nil {
		t.Fatal("approved a changed source")
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("stale approval modified destination")
	}
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	v, err := localCommand(append(args, "--approve", plan.(object)["approval"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	r := v.(object)["result"].(recovery.ImageResult)
	got, err := os.ReadFile(r.CopyPath)
	if err != nil || r.Status != "repaired" || !bytes.Equal(got, b.Bytes()) {
		t.Fatal(r, err)
	}
	original, err := os.ReadFile(src)
	if err != nil || !bytes.Equal(original, data) {
		t.Fatal("source modified", err)
	}
}
