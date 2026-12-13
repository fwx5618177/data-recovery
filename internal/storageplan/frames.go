package storageplan

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"
)

const (
	magic       = "DR3/v1"
	parityMagic = "DR3/v2"
	chunkSize   = 1 << 20
	saltSize    = 16
	headerSize  = len(magic) + saltSize + 1
)

var errCorrupt = errors.New("归档口令错误、分片不完整或内容被更改")

type stream struct {
	salt          [saltSize]byte
	aead          cipher.AEAD
	counter       uint64
	files         [3]*os.File
	buf           []byte
	requiredParts int
	parity        []byte
}

func (s *stream) format() string {
	if s.requiredParts == 2 {
		return parityMagic
	}
	return magic
}

func (s *stream) init(password []byte) error {
	key := argon2.IDKey(password, s.salt[:], 3, 64*1024, 2, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	s.aead, err = cipher.NewGCM(block)
	if err != nil {
		return err
	}
	s.buf = make([]byte, chunkSize+s.aead.Overhead())
	if s.requiredParts == 2 {
		s.parity = make([]byte, len(s.buf)/2)
	}
	return nil
}

// A fresh random salt derives an independent key for every archive. Frame
// numbers are monotonic, starting at 1, and are never reused for that key.
func (s *stream) nonce() ([]byte, error) {
	if s.counter >= 1<<32-1 {
		return nil, errors.New("归档数据块过多，请拆分任务")
	}
	s.counter++
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], s.counter)
	return n[:], nil
}

func (s *stream) close() {
	clear(s.buf)
	clear(s.parity)
	s.aead = nil
	for i, f := range s.files {
		if f != nil {
			_ = f.Close()
			s.files[i] = nil
		}
	}
}

type writer struct {
	stream
	dst [3]*bufio.Writer
}

func newWriter(ctx context.Context, dirs, bindings []string, password []byte, requiredParts int) (*writer, error) {
	w := &writer{stream: stream{requiredParts: requiredParts}}
	if _, err := rand.Read(w.salt[:]); err != nil {
		return nil, err
	}
	if err := w.init(password); err != nil {
		return nil, err
	}
	// Keep creation counts from successful syscalls. Checking existence after
	// a failure could wrongly attribute another process's files to this job.
	var createdDirs, createdParts int
	fail := func(cause error) (*writer, error) {
		w.close()
		return nil, archiveFailure(ArchiveCreate, dirs[:createdDirs], createdParts, cause)
	}
	for i, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		r, created, err := createDirTracked(dir, bindings[i])
		if created {
			createdDirs++
		}
		if err != nil {
			return fail(err)
		}
		f, err := r.OpenFile(partFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		_ = r.Close()
		if err != nil {
			return fail(err)
		}
		createdParts++
		w.files[i] = f
		w.dst[i] = bufio.NewWriterSize(f, 128<<10)
		header := append(append([]byte(w.format()), w.salt[:]...), byte(i))
		if _, err = w.dst[i].Write(header); err != nil {
			return fail(err)
		}
	}
	return w, nil
}

func (w *writer) meta(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	defer clear(b)
	return w.frame(b)
}

// Encrypt first, then split each authenticated frame into three stripes.
// Frame size is public, but names, timestamps and file data are encrypted.
func (w *writer) frame(data []byte) error {
	if len(data) > chunkSize {
		return errors.New("归档记录过大")
	}
	n, err := w.nonce()
	if err != nil {
		return err
	}
	encrypted := w.aead.Seal(w.buf[:0], n, data, []byte(w.format()))
	pieces := w.stripes(len(encrypted))
	if w.requiredParts == 2 {
		if len(encrypted)%2 != 0 {
			w.buf[len(encrypted)] = 0
		}
		subtle.XORBytes(pieces[2], pieces[0], pieces[1])
	}
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(encrypted)))
	for i, dst := range w.dst {
		if _, err = dst.Write(length[:]); err != nil {
			return err
		}
		if _, err = dst.Write(pieces[i]); err != nil {
			return err
		}
	}
	return nil
}

// DR3/v1 stores three consecutive stripes. DR3/v2 stores two equal-sized
// ciphertext halves and their XOR. One zero byte pads odd ciphertext lengths.
func (s *stream) stripes(n int) [3][]byte {
	if s.requiredParts == 2 {
		half := (n + 1) / 2
		return [3][]byte{s.buf[:half], s.buf[half : 2*half], s.parity[:half]}
	}
	return [3][]byte{s.buf[:n/3], s.buf[n/3 : 2*n/3], s.buf[2*n/3 : n]}
}

func (w *writer) finish() error {
	for i, f := range w.files {
		if err := w.dst[i].Flush(); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		w.files[i] = nil
	}
	return nil
}

type reader struct {
	stream
	src    [3]*bufio.Reader
	hashes [3]hash.Hash
	paths  [3]string
	info   [3]os.FileInfo
}

func newReader(dirs []string, password []byte) (*reader, error) {
	r := &reader{}
	for i, dir := range dirs {
		if err := r.open(dir, i); err != nil {
			r.close()
			return nil, err
		}
	}
	if len(dirs) < r.requiredParts {
		r.close()
		return nil, errors.New("此归档需要全部三个分片目录")
	}
	if err := r.init(password); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *reader) open(dir string, index int) error {
	p, err := directory(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(p)
	if err != nil {
		return err
	}
	defer root.Close()
	fi, err := root.Lstat(partFile)
	if err != nil || !fi.Mode().IsRegular() || !eligible(fi, fi) {
		return errCorrupt
	}
	f, err := root.OpenFile(partFile, readFlags, 0)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil || !os.SameFile(st, fi) || !eligible(st, st) {
		_ = f.Close()
		return errCorrupt
	}
	h := sha256.New()
	src := bufio.NewReaderSize(io.TeeReader(f, h), 128<<10)
	var header [headerSize]byte
	if _, err = io.ReadFull(src, header[:]); err != nil {
		_ = f.Close()
		return errCorrupt
	}
	version := string(header[:len(magic)])
	if index == 0 {
		r.requiredParts = 3
		if version == parityMagic {
			r.requiredParts = 2
		}
	}
	salt := header[len(magic) : headerSize-1]
	i := int(header[headerSize-1])
	if version != r.format() || i >= 3 || r.files[i] != nil || index > 0 && !bytes.Equal(salt, r.salt[:]) {
		_ = f.Close()
		return errCorrupt
	}
	copy(r.salt[:], salt)
	r.files[i], r.src[i], r.hashes[i] = f, src, h
	r.paths[i], r.info[i] = filepath.Join(p, partFile), st
	return nil
}

func (r *reader) frame() ([]byte, error) {
	var size int
	var length [4]byte
	var pieces [3][]byte
	for i, src := range r.src {
		if src == nil {
			continue
		}
		if _, err := io.ReadFull(src, length[:]); err != nil {
			return nil, errCorrupt
		}
		n := int(binary.BigEndian.Uint32(length[:]))
		if n < r.aead.Overhead() || n > len(r.buf) || size != 0 && size != n {
			return nil, errCorrupt
		}
		if size == 0 {
			size = n
			pieces = r.stripes(size)
		}
		if _, err := io.ReadFull(src, pieces[i]); err != nil {
			return nil, errCorrupt
		}
	}
	if r.requiredParts == 2 && !r.reconstruct(pieces, size) {
		return nil, errCorrupt
	}
	n, err := r.nonce()
	if err != nil {
		return nil, err
	}
	plain, err := r.aead.Open(r.buf[:0], n, r.buf[:size], []byte(r.format()))
	if err != nil {
		return nil, errCorrupt
	}
	return plain, nil
}

// Never discard a supplied stripe to make a corrupt set pass verification.
// Every reconstructed frame still has to authenticate with AES-GCM.
func (r *reader) reconstruct(p [3][]byte, size int) bool {
	switch {
	case r.src[0] == nil:
		subtle.XORBytes(p[0], p[1], p[2])
	case r.src[1] == nil:
		subtle.XORBytes(p[1], p[0], p[2])
	case r.src[2] != nil:
		subtle.XORBytes(p[2], p[2], p[0])
		if !bytes.Equal(p[2], p[1]) {
			return false
		}
	}
	return size%2 == 0 || r.buf[size] == 0
}

func (r *reader) finish() ([]Part, error) {
	parts := make([]Part, 0, len(r.files))
	for i, f := range r.files {
		if f == nil {
			continue
		}
		if _, err := r.src[i].ReadByte(); err != io.EOF {
			return nil, errCorrupt
		}
		st, err := os.Lstat(r.paths[i])
		if err != nil || !os.SameFile(r.info[i], st) || st.Size() != r.info[i].Size() || !st.ModTime().Equal(r.info[i].ModTime()) {
			return nil, errCorrupt
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
		r.files[i] = nil
		parts = append(parts, Part{Number: i + 1, Path: r.paths[i], Bytes: st.Size(), SHA256: hex.EncodeToString(r.hashes[i].Sum(nil))})
	}
	return parts, nil
}
