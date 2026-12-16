package recovery

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"

	"data-recovery/internal/imagefile"
	"data-recovery/internal/types"
)

type contextWriter struct {
	ctx context.Context
	out io.Writer
}

func (c contextWriter) Write(data []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.out.Write(data)
}

// output 验证同目录的独占临时文件后才发布。expected < 0 表示来源未提供长度。
func (w *SafeWriter) output(file *types.RecoveredFile, path string, expected int64, stream func(io.Writer) error) error {
	if w.preview != nil {
		return stream(w.preview)
	}
	root := w.root
	if root == nil {
		// Standalone writer calls supply an explicit full output path.
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		var err error
		root, err = os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
	}
	stage, err := w.stageOutput(root, path, expected, stream)
	if err != nil {
		return err
	}
	return w.publishOutput(stage, file, stage.syncClose())
}

// A staged file is private until its own sync, close and read-back succeed.
// Only syncClose may run on a worker. All source reads, hashing, naming,
// duplicate decisions and publication remain on the recovery goroutine.
type stagedOutput struct {
	root               *os.Root
	tmp                *os.File
	tmpName, rel, path string
	stat               os.FileInfo
	digest             []byte
	expected           int64
}

func (s *stagedOutput) syncClose() error {
	return errors.Join(s.tmp.Sync(), s.tmp.Close())
}

func (w *SafeWriter) stageOutput(root *os.Root, path string, expected int64, stream func(io.Writer) error) (*stagedOutput, error) {
	rel, err := filepath.Rel(root.Name(), path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("输出路径不在恢复目录内")
	}
	dir := filepath.Dir(rel)
	if err := root.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("创建输出目录失败: %w", err)
	}
	tmpName := filepath.Join(dir, ".recovery-"+rand.Text())
	tmp, err := root.OpenFile(tmpName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败: %w", err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = tmp.Close()
			_ = root.Remove(tmpName)
		}
	}()

	h := sha256.New()
	out := io.MultiWriter(tmp, h)
	if w.ctx != nil {
		out = contextWriter{w.ctx, out}
	}
	if err := stream(out); err != nil {
		return nil, err
	}
	stat, err := tmp.Stat()
	if err != nil {
		return nil, err
	}
	if expected >= 0 && stat.Size() != expected {
		return nil, &PartialWriteError{OutputPath: path, Expected: expected, Written: stat.Size()}
	}
	ready = true
	return &stagedOutput{root: root, tmp: tmp, tmpName: tmpName, rel: rel, path: path, stat: stat, digest: h.Sum(nil), expected: expected}, nil
}

func (w *SafeWriter) publishOutput(s *stagedOutput, file *types.RecoveredFile, syncErr error) error {
	root, tmpName, rel, path := s.root, s.tmpName, s.rel, s.path
	defer func() { _ = root.Remove(tmpName) }()
	if syncErr != nil {
		return syncErr
	}
	if w.ctx != nil && w.ctx.Err() != nil {
		return w.ctx.Err()
	}
	stat, digest, expected := s.stat, s.digest, s.expected
	// Verify once after closing the writer. Keep the same bytes used for
	// verification so the decoder sees exactly the logical file exported.
	if isPhoto(file) && stat.Size() <= imagefile.MaxPhotoBytes {
		in, err := root.Open(tmpName)
		if err != nil {
			return err
		}
		w.photoBytes = make([]byte, stat.Size())
		_, readErr := io.ReadFull(in, w.photoBytes)
		size, statErr := in.Stat()
		closeErr := in.Close()
		if err := errors.Join(readErr, statErr, closeErr); err != nil {
			return err
		}
		got := sha256.Sum256(w.photoBytes)
		if size.Size() != stat.Size() || !os.SameFile(stat, size) || !sha256Equal(got[:], digest) {
			return errors.New("图片读取校验失败")
		}
	} else if err := verifyOutput(root, tmpName, digest); err != nil {
		return err
	}
	if w.ctx != nil && w.ctx.Err() != nil {
		return w.ctx.Err()
	}
	key := hex.EncodeToString(digest)
	if _, dup := w.seenHashes[key]; dup && file.Source == "carver" {
		file.SHA256 = key
		return nil
	}
	if err := publishExclusive(root, tmpName, rel, digest); err != nil {
		return fmt.Errorf("发布恢复文件 %s 失败: %w", path, err)
	}
	if expected < 0 {
		file.Size = stat.Size()
		file.SizeHuman = types.FormatSize(file.Size)
	}
	file.SHA256 = key
	applyTimestamps(root.Chtimes, rel, file)
	return nil
}

func verifyOutput(root *os.Root, path string, digest []byte) error {
	got, err := fileSHA256(root, path)
	if err != nil {
		return fmt.Errorf("回读文件失败: %w", err)
	}
	if !sha256Equal(got, digest) {
		return errors.New("SHA256 回读校验失败")
	}
	return nil
}

// 硬链接原子发布且不会替换同名文件。FAT 等不支持硬链接，回退到独占创建和二次校验。
func publishExclusive(root *os.Root, tmp, path string, digest []byte) error {
	err := root.Link(tmp, path)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	src, err := root.Open(tmp)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = verifyOutput(root, path, digest)
	}
	if err != nil {
		_ = root.Remove(path)
	}
	return err
}

func (w *SafeWriter) writeBytes(file *types.RecoveredFile, path string, data []byte, expected int64) error {
	return w.output(file, path, expected, func(out io.Writer) error {
		_, err := out.Write(data)
		return err
	})
}

// streamRange 严格按长度读取。只有文件系统标明的稀疏段允许补零。
func streamRange(out io.Writer, src io.ReaderAt, offset, length int64, sparse bool, buf []byte) error {
	if length < 0 || offset < 0 || offset > math.MaxInt64-length || (len(buf) == 0 && length > 0) {
		return errors.New("无效的文件范围")
	}
	for length > 0 {
		part := buf[:min(int64(len(buf)), length)]
		if sparse {
			clear(part)
		} else {
			if src == nil {
				return errors.New("读取器不可用")
			}
			n, err := src.ReadAt(part, offset)
			if err != nil && !(err == io.EOF && n == len(part)) {
				return fmt.Errorf("读取偏移 %d 失败: %w", offset, err)
			}
			if n != len(part) {
				return fmt.Errorf("读取偏移 %d 不完整: %w", offset, io.ErrUnexpectedEOF)
			}
		}
		if _, err := out.Write(part); err != nil {
			return err
		}
		length -= int64(len(part))
		offset += int64(len(part))
	}
	return nil
}
