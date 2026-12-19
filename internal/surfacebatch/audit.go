package surfacebatch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"data-recovery/internal/disk"
)

type AuditFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type AuditResult struct {
	Schema   string      `json:"schema"`
	Intact   bool        `json:"intact"`
	Pinned   bool        `json:"pinned"`
	Digest   string      `json:"digest"`
	Files    []AuditFile `json:"files"`
	Warnings []string    `json:"warnings"`
}

type nativeAudit struct {
	ctx       context.Context
	root      *os.Root
	result    AuditResult
	plan      *batchPlan
	pdf       bool
	remaining int64
	observed  map[string]os.FileInfo
}

// Audit opens only fixed artifact names and generated item numbers below dir.
// No recorded source, output location or previous directory is dereferenced.
func Audit(ctx context.Context, dir, digest string) (*AuditResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if digest != "" {
		if _, err := hex.DecodeString(digest); len(digest) != 64 || err != nil {
			return nil, errors.New("预期摘要须为 64 位 SHA-256 十六进制值")
		}
	}
	if strings.TrimSpace(dir) == "" || disk.IsDevicePath(dir) {
		return nil, errors.New("请指定原生批次报告目录")
	}
	dir = filepath.Clean(dir)
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() {
		return nil, errors.New("批次目录无效，不能使用链接")
	}
	root, err := openTaskRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	start, err := root.Stat(".")
	if err != nil || !os.SameFile(start, fi) {
		return nil, errors.New("批次目录已变化")
	}
	a := nativeAudit{ctx: ctx, root: root, remaining: 512 << 30, observed: make(map[string]os.FileInfo), result: AuditResult{Schema: "data-recovery.native-audit/v1", Warnings: []string{}}}
	if err = a.check(); err != nil {
		return nil, err
	}
	// Large logs can take much longer than the initial metadata checks.
	// Recheck the earlier files before returning their recorded digests.
	for file, info := range a.observed {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		now, e := root.Lstat(file)
		if e != nil || !now.Mode().IsRegular() || !os.SameFile(info, now) || info.Size() != now.Size() || !info.ModTime().Equal(now.ModTime()) {
			return nil, fmt.Errorf("核验期间文件已变化: %s", file)
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	end, err := os.Lstat(dir)
	if err != nil || !os.SameFile(start, end) {
		return nil, errors.New("核验期间批次目录发生变化")
	}
	slices.SortFunc(a.result.Files, func(x, y AuditFile) int { return strings.Compare(x.Path, y.Path) })
	h := sha256.New()
	fmt.Fprintln(h, a.result.Schema)
	if err = json.NewEncoder(h).Encode(a.result.Files); err != nil {
		return nil, err
	}
	a.result.Digest = hex.EncodeToString(h.Sum(nil))
	if digest != "" && !strings.EqualFold(a.result.Digest, digest) {
		return nil, errors.New("清单摘要与独立保存的 SHA-256 不一致")
	}
	a.result.Intact = true
	a.result.Pinned = digest != ""
	if digest == "" {
		a.result.Warnings = append(a.result.Warnings, "未提供独立保存的摘要。仅完成内部一致性检查，请另存本次清单摘要。")
	}
	return &a.result, nil
}

func (a *nativeAudit) check() error {
	var task TaskInfo
	if _, err := a.json("task.json", 1<<20, &task); err != nil {
		return err
	}
	if task.Schema != taskSchema || task.ID == "" || task.Output == "" || len(task.Items)+len(task.Progress) > 0 || task.Requested < 1 || task.Requested > 1024 ||
		task.Started.IsZero() || task.Updated.Before(task.Started) || (task.Status != "complete" && task.Status != "failed") {
		return errors.New("需要已结束且有完整报告的原生检测批次")
	}
	var b Batch
	if _, err := a.json("index.json", maxIndexBytes, &b); err != nil {
		return err
	}
	if validateTaskIndex(&task, &b) != nil || len(b.Items) != task.Requested || (b.Status == "complete") != (b.Error == "") {
		return errors.New("任务状态、数量或索引不一致")
	}
	if b.Status == "failed" {
		a.result.Warnings = append(a.result.Warnings, "批次执行失败。证据完整性与硬盘是否合格须分别判断。")
	}
	if task.PlanSHA256 != "" {
		p := new(batchPlan)
		if _, err := a.json("plan.json", maxIndexBytes, p); err != nil {
			return err
		}
		d, _, err := planDigest(p)
		n := task.Requested
		if err != nil || d != task.PlanSHA256 || p.Schema != planSchema || len(p.Paths) != n || len(p.Images) != n ||
			len(p.Carry) != 0 && len(p.Carry) != n || len(p.Serials) != 0 && len(p.Serials) != n || p.Prefix == "" ||
			p.Opt.Validate() != nil || p.Opt.ResumeFrom != "" || p.Jobs < 1 || p.Jobs > 8 {
			return errors.New("批次计划与任务不一致")
		}
		if err = p.normalizeDeviceIDs(); err != nil {
			return err
		}
		p.Serials, err = effectiveSerials(p.Paths, p.Serials, p.Opt.Serial)
		if err != nil {
			return err
		}
		a.plan, a.pdf = p, p.PDF
		if len(p.Carry) > 0 {
			a.result.Warnings = append(a.result.Warnings, "续扫只核对本批携带的快照及本批新增日志。原批次与此前的逐块日志需单独保存核验。")
		}
	} else {
		if !a.absent("plan.json") {
			return errors.New("离线批次出现额外的读测计划")
		}
		a.pdf = !a.absent("summary.pdf")
		a.result.Warnings = append(a.result.Warnings, "此批次为离线重建，仅核对本批结果与报告，原始分轮及逐块日志未随批次复制。")
	}
	counts := map[string]int{"A": 0, "B": 0, "C": 0, "D": 0, "F": 0, "UNKNOWN": 0}
	for i, it := range b.Items {
		dir := fmt.Sprintf("%03d", i+1)
		if !indexItemLocation(b.Output, it.Directory, i) {
			return fmt.Errorf("第 %d 项目录与批次编号不符", i+1)
		}
		if err := a.checkItem(i, dir, it); err != nil {
			return fmt.Errorf("第 %d 项核验失败: %w", i+1, err)
		}
		counts[it.Grade.Level]++
	}
	if !maps.Equal(counts, b.Counts) {
		return errors.New("批次定级统计与逐盘结果不符")
	}
	if a.pdf {
		a.result.Warnings = append(a.result.Warnings, "PDF 仅核验文件标识和字节摘要，未解析版面或核实签名。")
	}
	return a.report("summary", func(w io.Writer) error { return batchReport.Execute(w, &b) })
}

func (a *nativeAudit) report(name string, render func(io.Writer) error) error {
	h := sha256.New()
	if err := render(h); err != nil {
		return errors.New("报告内容不能重建")
	}
	got, err := a.hash(name+".html", 96<<20, nil)
	if err != nil {
		return err
	}
	if got != hex.EncodeToString(h.Sum(nil)) {
		return fmt.Errorf("%s.html 与当前版本重建的报告不一致", name)
	}
	if !a.pdf {
		if !a.absent(name + ".pdf") {
			return fmt.Errorf("出现计划外的 %s.pdf", name)
		}
		return nil
	}
	_, err = a.hash(name+".pdf", 128<<20, func(r io.Reader) error {
		var head [5]byte
		if _, e := io.ReadFull(r, head[:]); e != nil || string(head[:]) != "%PDF-" {
			return errors.New("无效 PDF")
		}
		_, e := io.Copy(io.Discard, r)
		return e
	})
	return err
}

func (a *nativeAudit) absent(name string) bool {
	_, err := a.root.Lstat(filepath.FromSlash(name))
	return errors.Is(err, fs.ErrNotExist)
}

func (a *nativeAudit) json(name string, maxBytes int64, v any) (string, error) {
	return a.hash(name, maxBytes, func(r io.Reader) error {
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		var canonical bytes.Buffer
		if json.Unmarshal(data, v) != nil || json.NewEncoder(&canonical).Encode(v) != nil || !bytes.Equal(data, canonical.Bytes()) {
			return errors.New("不是本版本生成的原始 JSON")
		}
		return nil
	})
}

type auditStream struct {
	ctx context.Context
	r   io.Reader
}

func (s auditStream) Read(p []byte) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.r.Read(p)
}

// The caller supplies only generated names. Reject links at every component,
// bind the open handle, and cap both individual streams and the total batch.
func (a *nativeAudit) hash(name string, maxBytes int64, inspect func(io.Reader) error) (string, error) {
	if err := a.ctx.Err(); err != nil {
		return "", err
	}
	if !fs.ValidPath(name) {
		return "", errors.New("无效清单路径")
	}
	for d := path.Dir(name); d != "."; d = path.Dir(d) {
		fi, err := a.root.Lstat(filepath.FromSlash(d))
		if err != nil || !fi.IsDir() {
			return "", fmt.Errorf("目录缺失或为链接: %s", d)
		}
	}
	file := filepath.FromSlash(name)
	fi, err := a.root.Lstat(file)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() < 0 || fi.Size() > min(maxBytes, a.remaining) {
		return "", fmt.Errorf("证据文件缺失、类型错误或超过限额: %s", name)
	}
	f, opened, err := openRecord(a.root, file)
	if err != nil {
		return "", fmt.Errorf("无法打开证据文件: %s", name)
	}
	defer f.Close()
	if !os.SameFile(fi, opened) || opened.Size() != fi.Size() {
		return "", fmt.Errorf("打开时文件已变化: %s", name)
	}
	h := sha256.New()
	lim := io.LimitedReader{R: auditStream{a.ctx, f}, N: fi.Size() + 1}
	reader := io.TeeReader(&lim, h)
	if inspect != nil {
		err = inspect(reader)
	} else {
		_, err = io.Copy(io.Discard, reader)
	}
	if e := a.ctx.Err(); e != nil {
		return "", e
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	end, e := a.root.Lstat(file)
	if e != nil || lim.N != 1 || !os.SameFile(opened, end) || end.Size() != opened.Size() || !end.ModTime().Equal(opened.ModTime()) {
		return "", fmt.Errorf("读取期间证据文件已变化: %s", name)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	a.result.Files = append(a.result.Files, AuditFile{Path: name, Size: fi.Size(), SHA256: sum})
	a.observed[file] = opened
	a.remaining -= fi.Size()
	return sum, nil
}
