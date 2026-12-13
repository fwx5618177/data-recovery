package zipstructure

import (
	"archive/zip"
	"bytes"
	"math"
	"testing"
)

func testArchive(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	if _, err := w.Create("example.txt"); err != nil {
		t.Fatal(err)
	}
	if err := w.SetComment("comment containing " + EOCD + " in text"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestValidRange(t *testing.T) {
	data := testArchive(t)
	size := int64(len(data))
	joined := bytes.NewReader(bytes.Repeat(data, 2))
	if !ValidRange(joined, 0, size) || !ValidRange(joined, size, size) {
		t.Fatal("valid ZIP rejected")
	}
	for _, s := range []int64{-1, 0, 22, size - 1, size + 1, size * 2, math.MaxInt64} {
		if ValidRange(joined, 0, s) {
			t.Fatalf("invalid size %d accepted", s)
		}
	}
	cd := bytes.Index(data, []byte("PK\x01\x02"))
	eocd := bytes.Index(data, []byte(EOCD))
	for _, idx := range []int{0, cd, cd + 28, cd + 42, eocd + 8, eocd + 12, eocd + 16, eocd + 20} {
		b := bytes.Clone(data)
		b[idx] ^= 1
		if ValidRange(bytes.NewReader(b), 0, size) {
			t.Errorf("metadata corruption at %d accepted", idx)
		}
	}
}

func TestZIP64Bounds(t *testing.T) {
	data := testArchive(t)
	i := bytes.Index(data, []byte(EOCD))
	tail := data[i:]
	z := make([]byte, 56+20)
	copy(z, "PK\x06\x06")
	le.PutUint64(z[4:], 44)
	le.PutUint64(z[24:], 1)
	le.PutUint64(z[32:], 1)
	le.PutUint64(z[40:], uint64(le.Uint32(tail[12:])))
	le.PutUint64(z[48:], uint64(le.Uint32(tail[16:])))
	copy(z[56:], "PK\x06\x07")
	le.PutUint64(z[64:], uint64(i))
	le.PutUint32(z[72:], 1)
	for j := 8; j < 20; j++ {
		tail[j] = 0xff
	}
	img := bytes.Join([][]byte{make([]byte, 512), data[:i], z, tail}, nil)
	if !ValidRange(bytes.NewReader(img), 512, int64(len(img))-512) {
		t.Fatal("valid ZIP64 rejected")
	}
	img[512+i+64]++
	if ValidRange(bytes.NewReader(img), 512, int64(len(img))-512) {
		t.Fatal("invalid locator accepted")
	}
}
