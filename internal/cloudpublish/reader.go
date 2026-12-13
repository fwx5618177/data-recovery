package cloudpublish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
)

// A final checksum after sending is too late to prevent exfiltration of
// substituted local content. Pin block hashes to the authenticated receipt,
// then verify each buffered block again before giving any of it to HTTP.
type checkedBody struct {
	ctx             context.Context
	file            io.ReadSeekCloser
	hashes          [][sha256.Size]byte
	buffer, pending []byte
	remaining       int64
}

// An Lstat followed by an ordinary Open is unsafe here. An exchanged FIFO
// would block before we could check its type or observe cancellation.
func openRegular(path string, before os.FileInfo) (*os.File, error) {
	if !before.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	if info, e := f.Stat(); e != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) || !samePathFile(path, before) {
		_ = f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}

func samePathFile(path string, before os.FileInfo) bool {
	now, err := os.Lstat(path)
	return err == nil && now.Mode().IsRegular() && os.SameFile(before, now) &&
		before.Size() == now.Size() && before.ModTime().Equal(now.ModTime())
}

func openPart(ctx context.Context, p storageplan.Part) (*os.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := filepath.Dir(p.Path)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || filepath.Base(p.Path) != "archive.dr3" {
		return nil, errArchive
	}
	before, err := os.Lstat(p.Path)
	if err != nil || !before.Mode().IsRegular() || before.Size() != p.Bytes {
		return nil, errArchive
	}
	f, err := openRegular(p.Path, before)
	if err != nil {
		return nil, errArchive
	}
	return f, nil
}

func openChecked(ctx context.Context, p storageplan.Part) (*checkedBody, error) {
	f, err := openPart(ctx, p)
	if err != nil {
		return nil, err
	}
	r := &checkedBody{ctx: ctx, file: f, remaining: p.Bytes, buffer: make([]byte, min(4<<20, p.Bytes))}
	if !r.pin(p.SHA256) {
		_ = f.Close()
		return nil, errArchive
	}
	return r, nil
}

func (r *checkedBody) pin(expected string) bool {
	h := sha256.New()
	for left := r.remaining; left > 0; {
		b := r.buffer[:min(int64(len(r.buffer)), left)]
		if r.ctx.Err() != nil {
			return false
		}
		if _, err := io.ReadFull(r.file, b); err != nil {
			return false
		}
		_, _ = h.Write(b)
		r.hashes = append(r.hashes, sha256.Sum256(b))
		left -= int64(len(b))
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return false
	}
	_, err := r.file.Seek(0, io.SeekStart)
	return err == nil
}

func (r *checkedBody) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(r.pending) == 0 {
		if r.remaining == 0 {
			return 0, io.EOF
		}
		b := r.buffer[:min(int64(len(r.buffer)), r.remaining)]
		if _, err := io.ReadFull(r.file, b); err != nil || sha256.Sum256(b) != r.hashes[0] {
			return 0, errArchive
		}
		r.pending = b
		r.hashes = r.hashes[1:]
		r.remaining -= int64(len(b))
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
