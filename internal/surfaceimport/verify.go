package surfaceimport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/surface"
)

const (
	maxIndex   = 64 << 20
	maxReport  = 512 << 20
	maxPreview = 160 << 20
)

// IndexSHA256 is returned to the importer so it can be retained independently
// from the archive. A self-consistent archive alone does not prove authorship.
type Verification struct {
	CaptureLogSHA256 string   `json:"captureLogSHA256,omitempty"`
	CaptureVerified  bool     `json:"captureVerified,omitempty"`
	ReceiptSHA256    string   `json:"receiptSHA256,omitempty"`
	CaptureSHA256    string   `json:"captureIndexSHA256,omitempty"`
	Schema           string   `json:"schema"`
	IndexSHA256      string   `json:"indexSHA256"`
	ImportStatus     string   `json:"importStatus"`
	Pinned           bool     `json:"pinned"`
	Intact           bool     `json:"intact"`
	CheckedFiles     int      `json:"checkedFiles"`
	Problems         []string `json:"problems,omitempty"`
}

func writeHashed(path string, write func(io.Writer) error) (string, error) {
	h := sha256.New()
	err := surface.WriteAtomic(path, func(w io.Writer) error {
		return write(io.MultiWriter(w, h))
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func archiveDigest(root *os.Root, name string, limit int64, copyTo io.Writer) (string, error) {
	fi, err := root.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > limit {
		return "", errors.New("文件不存在、过大或不是非空普通文件")
	}
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(fi, info) {
		return "", errors.New("文件已被替换")
	}
	h := sha256.New()
	var target io.Writer = h
	if copyTo != nil {
		target = io.MultiWriter(h, copyTo)
	}
	n, err := io.Copy(target, io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(after, fi) || n != fi.Size() || after.Size() != n || !fi.ModTime().Equal(after.ModTime()) {
		return "", errors.New("文件在校验期间发生变化")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (v *Verification) check(root *os.Root, name, expected string, limit int64) {
	got, err := archiveDigest(root, name, limit, nil)
	v.CheckedFiles++
	if err != nil || got != expected {
		v.Problems = append(v.Problems, filepath.Join(filepath.Base(root.Name()), name)+" 缺失或 SHA-256 不一致")
	}
}

func (v *Verification) checkItem(root *os.Root, n int, it Item) {
	name := fmt.Sprintf("%03d", n)
	// Ignore all saved paths. Derive each entry from its ordinal below the
	// explicitly selected directory, including after moving an entire archive.
	fi, err := root.Lstat(name)
	if err != nil || !fi.IsDir() {
		v.Problems = append(v.Problems, name+" 不是原始记录目录")
		return
	}
	dir, err := root.OpenRoot(name)
	if err != nil {
		v.Problems = append(v.Problems, name+" 无法打开")
		return
	}
	defer dir.Close()
	info, err := dir.Stat(".")
	if err != nil || !os.SameFile(fi, info) {
		v.Problems = append(v.Problems, name+" 目录发生变化")
		return
	}
	h := sha256.New()
	if err = json.NewEncoder(h).Encode(it); err != nil {
		v.Problems = append(v.Problems, name+" 记录无法核对")
		return
	}
	v.check(dir, "external.json", hex.EncodeToString(h.Sum(nil)), maxIndex)
	v.check(dir, "original.bin", it.SHA256, maxInput)
	if it.Screenshot != nil {
		v.check(dir, "view.png", it.Screenshot.PreviewSHA256, maxPreview)
	}
}

// Verify checks the declared files, including the exact per-item JSON bytes.
// Optional expectedSHA256 must be the independently retained index digest.
func Verify(dir, expectedSHA256 string) (*Verification, error) {
	if expectedSHA256 != "" {
		if b, e := hex.DecodeString(expectedSHA256); e != nil || len(b) != sha256.Size {
			return nil, errors.New("索引 SHA-256 应为 64 位十六进制")
		}
	}
	if strings.TrimSpace(dir) == "" || disk.IsDevicePath(dir) {
		return nil, errors.New("请选择外部导入批次目录")
	}
	fi, err := os.Lstat(filepath.Clean(dir))
	if err != nil || !fi.IsDir() {
		return nil, errors.New("请选择普通目录，不接受链接")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(fi, info) {
		return nil, errors.New("目录发生变化")
	}
	var buf bytes.Buffer
	digest, err := archiveDigest(root, "index.json", maxIndex, &buf)
	if err != nil {
		return nil, fmt.Errorf("无法读取 index.json: %w", err)
	}
	v := &Verification{Schema: "data-recovery.external-verification/v1", IndexSHA256: digest, CheckedFiles: 1}
	if expectedSHA256 != "" {
		if !strings.EqualFold(digest, expectedSHA256) {
			v.Problems = []string{"index.json 与另行留存的 SHA-256 不一致"}
			return v, errors.New(v.Problems[0])
		}
		v.Pinned = true
	}
	var b Batch
	if json.Unmarshal(buf.Bytes(), &b) != nil || b.Schema != "data-recovery.external/v1" || len(b.Items) == 0 || len(b.Items) > 256 || b.HTMLSHA256 == "" || b.Status != "complete" && b.Status != "failed" {
		return nil, errors.New("无效索引或旧批次缺少报告摘要")
	}
	// Generated JSON has a fixed encoding. Refuse duplicate or unknown fields,
	// trailing records and ambiguous interpretations of the index.
	h := sha256.New()
	if err = json.NewEncoder(h).Encode(b); err != nil || hex.EncodeToString(h.Sum(nil)) != digest || b.IndexSHA256 != "" {
		return nil, errors.New("索引内容与本版本存档格式不符")
	}
	v.ImportStatus = b.Status
	v.check(root, "summary.html", b.HTMLSHA256, maxReport)
	if b.PDFSHA256 != "" {
		v.check(root, "summary.pdf", b.PDFSHA256, maxReport)
	} else if _, e := root.Lstat("summary.pdf"); !os.IsNotExist(e) {
		v.Problems = append(v.Problems, "存在未登记的 summary.pdf")
	}
	for i, it := range b.Items {
		v.checkItem(root, i+1, it)
	}
	v.Intact = len(v.Problems) == 0
	if !v.Intact {
		return v, fmt.Errorf("%d 项校验未通过，请检查原始归档", len(v.Problems))
	}
	return v, nil
}
