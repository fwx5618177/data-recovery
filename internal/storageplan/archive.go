package storageplan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const partFile = "archive.dr3"

type Receipt struct {
	ID            string `json:"id"`
	Digest        string `json:"digest"`
	RequiredParts int    `json:"requiredParts"`
	Files         int    `json:"files"`
	Bytes         int64  `json:"bytes"`
	Parts         []Part `json:"parts"`
}

type Part struct {
	Number int    `json:"number"`
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type summary struct {
	Digest string `json:"digest"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
}

var errChanged = errors.New("冷数据清单或文件身份已变化，请重新检查并确认")

// ArchiveError reports only paths created by this attempt. A path may have
// been moved or replaced since creation. Never use this list for auto-removal.
type ArchiveError struct {
	Stage        string
	CreatedDirs  []string
	CreatedParts []string
	Err          error
}

const (
	ArchiveCreate = "创建本地分片"
	ArchiveWrite  = "写入本地分片"
	ArchiveSync   = "同步并关闭本地分片"
	ArchiveVerify = "回读校验本地分片"
	ArchiveMatch  = "核对归档清单"
)

func (e *ArchiveError) Unwrap() error { return e.Err }

func (e *ArchiveError) Error() string {
	if len(e.CreatedDirs) == 0 {
		return fmt.Sprintf("%s失败。本次未创建任何目录或分片，请检查目标后重试。原因：%v", e.Stage, e.Err)
	}
	advice := "分片可能不完整，请保留原件，检查残留文件后选择三个新目录重新审核并归档"
	switch e.Stage {
	case ArchiveVerify:
		advice = "三份本地分片已写完，尚未通过校验。请保留原件，使用原三个目录和口令重跑 wish verify，核对 digest 与审核清单是否一致"
	case ArchiveMatch:
		advice = "三份本地分片已写完，但与审核清单不符。请保留原件，勿使用这批分片，检查目录并重新审核"
	}
	return fmt.Sprintf("%s失败。%s。本次已创建目录 %q，已创建分片 %q。原因：%v", e.Stage, advice, e.CreatedDirs, e.CreatedParts, e.Err)
}

func archiveFailure(stage string, dirs []string, parts int, err error) error {
	e := &ArchiveError{Stage: stage, CreatedDirs: slices.Clone(dirs), Err: err}
	for _, dir := range dirs[:parts] {
		e.CreatedParts = append(e.CreatedParts, filepath.Join(dir, partFile))
	}
	return e
}

func checkInput(ctx context.Context, outputs []string, password []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(password) < 12 || len(password) > 1024 {
		return errors.New("归档口令须为 12–1024 字节")
	}
	if len(outputs) < 2 || len(outputs) > 3 {
		return errors.New("校验和恢复需要三个分片目录，冗余归档也可提供任意两个")
	}
	return nil
}

// target only creates a direct child of an existing real parent directory.
// Nested outputs or outputs inside any input would break the reviewed scope.
func target(path string, existing []string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", errors.New("输出目录不可为空")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent, base := filepath.Dir(abs), filepath.Base(abs)
	if !portable(base) {
		return "", errors.New("无效的输出目录名")
	}
	p, err := directory(parent)
	if err != nil {
		return "", err
	}
	dest := filepath.Join(p, base)
	if overlaps(dest, existing) {
		return "", errors.New("目标目录不可重叠或位于来源目录内")
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return "", fmt.Errorf("输出目录已存在或无法核实，请指定新目录 %s", dest)
	}
	return dest, nil
}

func binding(path string, parent *os.Root) (string, error) {
	f, err := parent.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	id, err := dirID(f)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(path + "\x00" + id))
	return hex.EncodeToString(digest[:]), nil
}

func createDir(path, expected string) (*os.Root, error) {
	root, _, err := createDirTracked(path, expected)
	return root, err
}

// Mkdir may succeed even if the subsequent identity check or open fails.
func createDirTracked(path, expected string) (*os.Root, bool, error) {
	parent, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, false, err
	}
	defer parent.Close()
	if expected != "" {
		current, err := binding(path, parent)
		if err != nil || current != expected {
			return nil, false, errors.New("目标父目录已更改")
		}
	}
	name := filepath.Base(path)
	if err := parent.Mkdir(name, 0700); err != nil {
		return nil, false, err
	}
	st, err := parent.Lstat(name)
	if err != nil || !st.IsDir() || !eligible(st, st) {
		return nil, true, errChanged
	}
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, true, err
	}
	actual, err := child.Stat(".")
	if err != nil || !os.SameFile(st, actual) {
		_ = child.Close()
		return nil, true, errChanged
	}
	return child, true, nil
}

// PreviewDestination binds a new local path to its existing parent without
// creating any files. Pass both results unchanged to CreateDestination.
func PreviewDestination(path string) (string, string, error) {
	return previewDestination(path, nil)
}

func previewDestination(path string, existing []string) (string, string, error) {
	dir, err := target(path, existing)
	if err != nil {
		return "", "", err
	}
	parent, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return "", "", err
	}
	defer parent.Close()
	id, err := binding(dir, parent)
	if err != nil {
		return "", "", err
	}
	return dir, id, nil
}

// CreateDestination requires a previously reviewed, unused local path.
// A failed identity check after creation may leave the new directory behind.
func CreateDestination(path, expected string) (*os.Root, error) {
	dir, err := target(path, nil)
	if err != nil {
		return nil, err
	}
	if expected == "" || dir != path {
		return nil, errors.New("请使用审核时的目标目录和摘要")
	}
	return createDir(dir, expected)
}

func targets(inv *Inventory, outputs []string) ([]string, []string, error) {
	if len(outputs) != 3 {
		return nil, nil, errors.New("需要三个新目录")
	}
	selected := slices.Clone(inv.Directories)
	var bindings []string
	for _, out := range outputs {
		dir, id, err := previewDestination(out, selected)
		if err != nil {
			return nil, nil, err
		}
		bindings = append(bindings, id)
		selected = append(selected, dir)
	}
	return selected[len(inv.Directories):], bindings, nil
}

// PrepareOutputs validates all targets and computes content hashes for approval.
// For cancellable jobs prefer PrepareOutputsContext.
func PrepareOutputs(inv *Inventory, outputs []string) ([]string, error) {
	return PrepareOutputsContext(context.Background(), inv, outputs)
}

// PrepareOutputsContext reads only the selected cold files. A completed review
// binds directory identities, paths, file metadata and exact content digests.
func PrepareOutputsContext(ctx context.Context, inv *Inventory, outputs []string) ([]string, error) {
	return PrepareOutputsWithThreshold(ctx, inv, outputs, 3)
}

// PrepareOutputsWithThreshold binds the minimum number of parts to the
// approved inventory. Both modes always write three separate files.
func PrepareOutputsWithThreshold(ctx context.Context, inv *Inventory, outputs []string, requiredParts int) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if requiredParts != 2 && requiredParts != 3 {
		return nil, errors.New("恢复所需分片数只能为 2 或 3")
	}
	if inv == nil || len(inv.Cold) == 0 {
		return nil, errors.New("没有可归档的冷数据")
	}
	if inv.Digest != inv.digest() {
		return nil, errChanged
	}
	for _, e := range inv.Cold {
		if !portable(e.Path) || e.Root < 0 || e.Root >= len(inv.Directories) || e.Size < 0 {
			return nil, errChanged
		}
	}
	dest, bindings, err := targets(inv, outputs)
	if err != nil {
		return nil, err
	}
	preview := *inv
	preview.TargetBindings = bindings
	preview.RequiredParts = requiredParts
	preview.Cold = slices.Clone(inv.Cold)
	if err = processSources(ctx, &preview, nil); err != nil {
		return nil, err
	}
	preview.Digest = preview.digest()
	preview.recommend()
	*inv = preview
	return dest, nil
}

// Archive does not upload or delete anything. Only local encrypted shards
// are created. Verify them from all three sync roots before reporting success.
func Archive(ctx context.Context, inv *Inventory, outputs []string, password []byte) (*Receipt, error) {
	if len(outputs) != 3 {
		return nil, errors.New("归档必须提供三个新目录")
	}
	if err := checkInput(ctx, outputs, password); err != nil {
		return nil, err
	}
	if inv == nil || len(inv.Cold) == 0 {
		return nil, errors.New("没有可归档的冷数据")
	}
	if inv.Digest != inv.digest() || len(inv.TargetBindings) != 3 || inv.RequiredParts != 2 && inv.RequiredParts != 3 {
		return nil, errChanged
	}
	current, err := Analyze(ctx, inv.Directories, inv.Days)
	if err != nil {
		return nil, err
	}
	if current.ColdFiles != inv.ColdFiles || len(inv.Cold) != len(current.Cold) || current.ColdBytes != inv.ColdBytes {
		return nil, errChanged
	}
	dest, bindings, err := targets(current, outputs)
	if err != nil {
		return nil, err
	}
	current.TargetBindings = bindings
	current.RequiredParts = inv.RequiredParts
	for i, e := range inv.Cold {
		if len(e.SHA256) != 64 {
			return nil, errChanged
		}
		current.Cold[i].SHA256 = e.SHA256
	}
	current.Digest = current.digest()
	if inv.Digest != current.Digest {
		return nil, errChanged
	}
	if err = writeArchive(ctx, current, dest, password); err != nil {
		return nil, err
	}
	receipt, err := Verify(ctx, dest, password)
	if err != nil {
		return nil, archiveFailure(ArchiveVerify, dest, len(dest), err)
	}
	if receipt.RequiredParts != current.RequiredParts || receipt.Digest != current.Digest || receipt.Files != current.ColdFiles || receipt.Bytes != current.ColdBytes {
		return nil, archiveFailure(ArchiveMatch, dest, len(dest), errChanged)
	}
	return receipt, nil
}

func writeArchive(ctx context.Context, inv *Inventory, dirs []string, password []byte) error {
	w, err := newWriter(ctx, dirs, inv.TargetBindings, password, inv.RequiredParts)
	if err != nil {
		return err
	}
	defer w.close()
	if err = w.meta(summary{inv.Digest, inv.ColdFiles, inv.ColdBytes}); err != nil {
		return archiveFailure(ArchiveWrite, dirs, len(dirs), err)
	}
	if err = processSources(ctx, inv, w); err != nil {
		return archiveFailure(ArchiveWrite, dirs, len(dirs), err)
	}
	// A missing authenticated terminator distinguishes incomplete writes.
	if err = w.frame(nil); err != nil {
		return archiveFailure(ArchiveWrite, dirs, len(dirs), err)
	}
	if err = w.finish(); err != nil {
		return archiveFailure(ArchiveSync, dirs, len(dirs), err)
	}
	return nil
}

func processSources(ctx context.Context, inv *Inventory, w *writer) error {
	buf := make([]byte, chunkSize)
	defer clear(buf)
	for i, dir := range inv.Directories {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := writeRoot(ctx, w, inv, i, dir, buf); err != nil {
			return err
		}
	}
	return nil
}

func writeRoot(ctx context.Context, w *writer, inv *Inventory, index int, dir string, buf []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	opened, err := root.Stat(".")
	if err != nil {
		return err
	}
	for k := range inv.Cold {
		e := &inv.Cold[k]
		if e.Root != index {
			continue
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = writeFile(ctx, w, root, e, buf); err != nil {
			return fmt.Errorf("归档 %s 失败: %w", e.Path, err)
		}
	}
	now, err := os.Lstat(dir)
	if err != nil || !os.SameFile(opened, now) {
		return errChanged
	}
	return nil
}

func writeFile(ctx context.Context, w *writer, root *os.Root, e *Entry, buf []byte) error {
	base, err := root.Stat(".")
	if err != nil {
		return err
	}
	rel := filepath.FromSlash(e.Path)
	for parent := filepath.Dir(rel); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() || !eligible(info, base) {
			return errChanged
		}
	}
	before, err := root.Lstat(rel)
	if err != nil || !before.Mode().IsRegular() || !eligible(before, base) {
		return errChanged
	}
	f, err := root.OpenFile(rel, readFlags, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	check := func() error {
		st, err := f.Stat()
		if err != nil || !os.SameFile(before, st) || !eligible(st, base) || st.Size() != e.Size || st.ModTime().UnixNano() != e.ModifiedNs {
			return errChanged
		}
		id, err := identity(f.Name(), st, f)
		if err != nil || id != e.Identity {
			return errChanged
		}
		now, err := root.Lstat(rel)
		if err != nil || !os.SameFile(now, st) || !eligible(now, base) {
			return errChanged
		}
		return nil
	}
	if err = check(); err != nil {
		return err
	}
	if w != nil {
		if err = w.meta(e.archiveMetadata()); err != nil {
			return err
		}
	}
	h := sha256.New()
	for left := e.Size; left > 0; {
		if err = ctx.Err(); err != nil {
			return err
		}
		n := min(left, int64(len(buf)))
		if _, err = io.ReadFull(f, buf[:n]); err != nil {
			return err
		}
		_, _ = h.Write(buf[:n])
		if w != nil {
			if err = check(); err != nil {
				return err
			}
			if err = w.frame(buf[:n]); err != nil {
				return err
			}
		}
		left -= n
	}
	if err = check(); err != nil {
		return err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if w == nil {
		e.SHA256 = sum
	} else if e.SHA256 != sum {
		return errChanged
	}
	return nil
}

// Verify authenticates and reads every frame without writing plaintext.
func Verify(ctx context.Context, outputs []string, password []byte) (*Receipt, error) {
	return readArchive(ctx, outputs, password, nil, nil)
}

// Restore first verifies the whole archive, then extracts to a fresh, private
// directory. Existing files and original sources are never overwritten.
func Restore(ctx context.Context, outputs []string, password []byte, destination string) (*Receipt, error) {
	return restore(ctx, outputs, password, destination, nil, "")
}

// RestoreChecked binds a separate confirmation step to the exact receipt
// returned by Verify and the path and parent returned by PreviewDestination.
// A replacement archive with the same password must not be extracted.
func RestoreChecked(ctx context.Context, outputs []string, password []byte, destination string, expected *Receipt, parentBinding string) (*Receipt, error) {
	if expected == nil || expected.ID == "" || expected.Digest == "" || len(expected.Parts) != len(outputs) ||
		len(parentBinding) != sha256.Size*2 {
		return nil, errors.New("请先校验所选分片并确认还原位置")
	}
	return restore(ctx, outputs, password, destination, expected, parentBinding)
}

func (r *Receipt) matches(expected *Receipt) bool {
	return r.ID == expected.ID && r.Digest == expected.Digest && r.RequiredParts == expected.RequiredParts &&
		r.Files == expected.Files && r.Bytes == expected.Bytes && slices.Equal(r.Parts, expected.Parts)
}

func restore(ctx context.Context, outputs []string, password []byte, destination string, expected *Receipt, parentBinding string) (*Receipt, error) {
	checked, err := Verify(ctx, outputs, password)
	if err != nil {
		return nil, err
	}
	if expected != nil && !checked.matches(expected) {
		return nil, errors.New("分片与已校验的归档不一致，请重新校验并确认")
	}
	var inputs []string
	for _, p := range checked.Parts {
		inputs = append(inputs, filepath.Dir(p.Path))
	}
	dest, err := target(destination, inputs)
	if err != nil {
		return nil, err
	}
	if expected != nil && destination != dest {
		return nil, errors.New("还原目录已变化，请重新确认")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	root, err := createDir(dest, parentBinding)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const pending = ".restore-incomplete"
	if err = root.WriteFile(pending, []byte(checked.ID), 0600); err != nil {
		return nil, err
	}
	receipt, err := readArchive(ctx, inputs, password, root, checked)
	if err != nil {
		return nil, err
	}
	if !receipt.matches(checked) {
		return nil, errChanged
	}
	if err = root.Remove(pending); err != nil {
		return nil, err
	}
	return receipt, nil
}

func readArchive(ctx context.Context, dirs []string, password []byte, out *os.Root, expected *Receipt) (*Receipt, error) {
	if err := checkInput(ctx, dirs, password); err != nil {
		return nil, err
	}
	r, err := newReader(dirs, password)
	if err != nil {
		return nil, err
	}
	defer r.close()
	receipt := &Receipt{ID: hex.EncodeToString(r.salt[:]), RequiredParts: r.requiredParts}
	if expected != nil && (receipt.ID != expected.ID || receipt.RequiredParts != expected.RequiredParts) {
		return nil, errChanged
	}
	var s summary
	data, err := r.frame()
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &s) != nil || s.Files < 1 || s.Files > maxColdFiles || s.Bytes < 0 || len(s.Digest) != 64 {
		return nil, errCorrupt
	}
	if _, err = hex.DecodeString(s.Digest); err != nil {
		return nil, errCorrupt
	}
	receipt.Digest = s.Digest
	if expected != nil && s.Digest != expected.Digest {
		return nil, errChanged
	}
	var last Entry
	for i := 0; i < s.Files; i++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		data, err = r.frame()
		if err != nil {
			return nil, err
		}
		var e Entry
		if json.Unmarshal(data, &e) != nil || !portable(e.Path) || e.Root < 0 || e.Root >= maxRoots || e.Size < 0 || e.Size > s.Bytes-receipt.Bytes ||
			(e.Root < last.Root || e.Root == last.Root && comparePath(last.Path, e.Path) >= 0) {
			return nil, errCorrupt
		}
		if err = extract(ctx, r, e, out); err != nil {
			return nil, err
		}
		receipt.Files++
		receipt.Bytes += e.Size
		last = e
	}
	if data, err = r.frame(); err != nil || len(data) != 0 || receipt.Bytes != s.Bytes {
		return nil, errCorrupt
	}
	receipt.Parts, err = r.finish()
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

// WalkDir sorts names within each directory; "a/z" precedes "a.txt".
func comparePath(a, b string) int {
	return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/"))
}

func extract(ctx context.Context, r *reader, e Entry, out *os.Root) error {
	h := sha256.New()
	var f *os.File
	name := filepath.Join(fmt.Sprintf("source-%03d", e.Root+1), filepath.FromSlash(e.Path))
	if out != nil {
		if err := out.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		var err error
		f, err = out.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer f.Close()
	}
	for left := e.Size; left > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := r.frame()
		if err != nil {
			return err
		}
		if int64(len(data)) != min(left, int64(chunkSize)) {
			return errCorrupt
		}
		_, _ = h.Write(data)
		if f != nil {
			if _, err = f.Write(data); err != nil {
				return err
			}
		}
		left -= int64(len(data))
	}
	if e.SHA256 != hex.EncodeToString(h.Sum(nil)) {
		return errCorrupt
	}
	if f != nil {
		// Update only the descriptor we created. A swapped path must never
		// redirect metadata changes to another file.
		if err := setModified(f, e.ModifiedNs); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		return f.Close()
	}
	return nil
}
