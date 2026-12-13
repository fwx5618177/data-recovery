package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"data-recovery/internal/safefile"
)

const maxPayloadBytes int64 = 1 << 30

var errPayload = errors.New("更新包长度、路径或 SHA-256 校验失败")

func validPayload(size int64, digest string) bool {
	if size <= 0 || size > maxPayloadBytes || len(digest) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// Allow only the documented macOS aliases and actual Windows short names.
func payloadPath(path string) bool {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.ToSlash(path), "//") {
		return false
	}
	want, err := safefile.ExpandLocalName(path)
	if err != nil {
		return false
	}
	got, err := filepath.EvalSymlinks(path)
	return err == nil && (want == got || runtime.GOOS == "windows" && strings.EqualFold(want, got))
}

func payloadDirectory(path string) (*os.Root, error) {
	if !payloadPath(path) {
		return nil, errPayload
	}
	before, err := os.Lstat(path)
	if err != nil || !before.IsDir() {
		return nil, errPayload
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	st, err := root.Stat(".")
	if err != nil || !os.SameFile(before, st) || !payloadPath(path) {
		_ = root.Close()
		return nil, errPayload
	}
	return root, nil
}

func payloadOpen(path string) (*os.File, error) {
	if filepath.Clean(path) != path || !payloadPath(filepath.Dir(path)) || strings.ContainsAny(filepath.Base(path), "/\\:\x00\r\n") {
		return nil, errPayload
	}
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || !payloadPath(path) || before.Size() < 1 || before.Size() > maxPayloadBytes {
		return nil, errPayload
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return nil, err
	}
	if st, e := f.Stat(); e != nil || !os.SameFile(st, before) || st.Size() != before.Size() || !payloadSingleLink(f) || !payloadPath(path) {
		_ = f.Close()
		return nil, errPayload
	}
	return f, nil
}

type payloadReader struct {
	ctx context.Context
	r   io.Reader
}

func (r payloadReader) Read(dst []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(dst)
}

func payloadHash(ctx context.Context, f *os.File) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, payloadReader{ctx, io.NewSectionReader(f, 0, maxPayloadBytes+1)})
	if err != nil {
		return "", 0, err
	}
	if n < 1 || n > maxPayloadBytes {
		return "", 0, errPayload
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func payloadTemp(root *os.Root) (*os.File, string, error) {
	name := ".dr-" + rand.Text()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	return f, name, err
}

func payloadUnused(root *os.Root, name string) error {
	if !filepath.IsLocal(name) || name != filepath.Base(name) || name == "." || strings.ContainsAny(name, "/\\:\x00\r\n") || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return errPayload
	}
	if _, err := root.Lstat(name); !os.IsNotExist(err) {
		return fmt.Errorf("更新目标已存在或无法验证: %w", os.ErrExist)
	}
	return nil
}

// Link is an atomic, no-replace publish. Never use Rename over a destination
// that could have appeared after the last existence check.
func payloadPublish(root *os.Root, f *os.File, tmp, leaf string) error {
	if err := f.Sync(); err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	current, err := root.Lstat(tmp)
	if err != nil || !os.SameFile(st, current) || !payloadSingleLink(f) {
		return errPayload
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = root.Link(tmp, leaf); err != nil {
		return err
	}
	if err = root.Remove(tmp); err != nil {
		return err
	}
	after, err := root.Lstat(leaf)
	if err != nil || !os.SameFile(st, after) {
		return errPayload
	}
	return nil
}

func payloadCreate(ctx context.Context, out string, write func(*os.File) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if filepath.Clean(out) != out || !filepath.IsAbs(out) {
		return errPayload
	}
	root, err := payloadDirectory(filepath.Dir(out))
	if err != nil {
		return err
	}
	defer root.Close()
	leaf := filepath.Base(out)
	if err = payloadUnused(root, leaf); err != nil {
		return err
	}
	f, name, err := payloadTemp(root)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = root.Remove(name) }()
	if err = write(f); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return payloadPublish(root, f, name, leaf)
}
