//go:build !windows

package disk

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

type alignedOnly struct{ io.ReaderAt }

func (r alignedOnly) ReadAt(p []byte, off int64) (int, error) {
	if off%4096 != 0 || len(p)%4096 != 0 {
		return 0, errors.New("unaligned read")
	}
	return r.ReaderAt.ReadAt(p, off)
}

func TestReadAlignedAt(t *testing.T) {
	data := make([]byte, 16<<10)
	for i := range data {
		data[i] = byte(i % 251)
	}
	r := alignedOnly{bytes.NewReader(data)}
	for _, tc := range [][2]int{{3, 10}, {4095, 5}, {512, 12288}, {0, 8192 + 64}, {4096, 4096}, {16383, 20}, {16384, 2}} {
		start, size := tc[0], tc[1]
		buf := make([]byte, size)
		n, err := readAlignedAt(r, buf, int64(start), 4096)
		want := data[start:min(start+size, len(data))]
		if n != len(want) || !bytes.Equal(buf[:n], want) || (len(want) < size) != errors.Is(err, io.EOF) || (n == size && err != nil) {
			t.Errorf("read %v got %d bytes, %v", tc, n, err)
		}
	}
}
