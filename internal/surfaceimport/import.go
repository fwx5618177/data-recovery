// Package surfaceimport archives and compares third-party disk reports.
// An external measurement never becomes a surface.Result or an acceptance grade.
package surfaceimport

import (
	"bytes"
	"context"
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

type Options struct {
	Output      string
	Format      string
	PDF         bool
	Files       []string
	Native      []string
	Attachments map[int]int
}

type Batch struct {
	HTMLSHA256  string `json:"htmlSHA256,omitempty"`
	PDFSHA256   string `json:"pdfSHA256,omitempty"`
	IndexSHA256 string `json:"indexSHA256,omitempty"`
	Schema      string `json:"schema"`
	Output      string `json:"output"`
	Status      string `json:"status"`
	Items       []Item `json:"items"`
	Error       string `json:"error,omitempty"`
}

type Item struct {
	Screenshot *Screenshot `json:"screenshot,omitempty"`
	File       string      `json:"file"`
	Directory  string      `json:"directory"`
	SHA256     string      `json:"sha256,omitempty"`
	Data       *Data       `json:"external,omitempty"`
	Notes      []string    `json:"notes,omitempty"`
	Native     []Match     `json:"nativeMatches,omitempty"`
	Error      string      `json:"error,omitempty"`
}

type Match struct {
	ID     string `json:"id"`
	Serial string `json:"serial"`
	Status string `json:"status"`
	Size   int64  `json:"sizeBytes"`
	Read   int64  `json:"readBytes"`
	Errors int64  `json:"errorBlocks"`
	Slow   int64  `json:"slowBlocks"`
	Grade  string `json:"grade"`
}

func (it *Item) compare(reports []*surface.Result) {
	d := it.Data
	switch d.ToolBasis {
	case "inferred":
		it.Notes = append(it.Notes, "工具仅按字段特征推断，请核对原始来源。")
	case "specified":
		it.Notes = append(it.Notes, "工具名称来自导入参数。")
	}
	if d.Errors != nil && *d.Errors == 0 && d.LogErrors > 0 {
		it.Notes = append(it.Notes, "汇总记录为零错误，日志仍有读错，请确认同一轮次的最终结果。")
	}
	switch d.coverage() {
	case "unknown":
		it.Notes = append(it.Notes, "日志未提供可核对的终点进度，实际完成情况未知。")
	case "conflict":
		it.Notes = append(it.Notes, "进度、状态或最后位置的记录相互冲突，不能确认本轮完成。")
	}
	if d.NonFinal {
		it.Notes = append(it.Notes, "检测记录含未完成、停止或断开状态，请复核原件及检测范围。")
	}
	if d.Progress != nil && *d.Progress < 100 || d.Last != nil && d.End != nil && *d.Last < *d.End {
		it.Notes = append(it.Notes, "进度或最后位置显示尚未到达目标终点。")
	}
	if d.End != nil && d.Last == nil {
		it.Notes = append(it.Notes, "目标终点不等于最后实读位置，无法核对覆盖范围。")
	}
	if d.Errors != nil && *d.Errors > 0 || d.Damaged != nil && *d.Damaged > 0 || d.LogErrors > 0 {
		it.Notes = append(it.Notes, "第三方记录存在错误或损坏块，请核对原件。")
	}
	if !disk.ValidSerial(d.Serial) {
		it.Notes = append(it.Notes, "缺少可核对的序列号，未关联原生记录。")
		return
	}
	for _, r := range reports {
		if !r.IsDevice || r.Before == nil || r.After == nil || r.Before.Serial != d.Serial || r.After.Serial != d.Serial {
			continue
		}
		if d.Model != "" && r.Before.Model != "" && !strings.EqualFold(strings.Join(strings.Fields(d.Model), " "), strings.Join(strings.Fields(r.Before.Model), " ")) {
			it.Notes = append(it.Notes, r.ID+" 序列号相同但型号不符，未关联。")
			continue
		}
		if d.Size != nil && *d.Size != r.Size || d.CapacityLBA != nil && (r.Sector <= 0 || r.Size%int64(r.Sector) != 0 || r.Size/int64(r.Sector) != *d.CapacityLBA) {
			it.Notes = append(it.Notes, r.ID+" 容量或扇区口径不一致，未关联。")
			continue
		}
		it.Native = append(it.Native, Match{ID: r.ID, Serial: d.Serial, Status: r.Status, Size: r.Size, Read: r.Read, Errors: r.Errors, Slow: r.Bins[4], Grade: r.Assess().Level})
		if d.Errors != nil && (*d.Errors > 0) != (r.Errors > 0) {
			it.Notes = append(it.Notes, r.ID+" 与外部读错记录存在差异，请核对覆盖范围、时间和块大小。")
		}
	}
	if len(reports) > 0 && len(it.Native) == 0 {
		it.Notes = append(it.Notes, "未匹配到可核对的原生记录。")
	}
}

const maxInput = 16 << 20

// Require a regular file before opening so named pipes, device aliases and
// active logs cannot inadvertently be used as immutable evidence.
func rawFile(path string) ([]byte, error) {
	if disk.IsDevicePath(path) {
		return nil, errors.New("不接受设备路径")
	}
	dir, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var buf bytes.Buffer
	if _, err = archiveDigest(dir, filepath.Base(path), maxInput, &buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (b *Batch) read(it *Item, opt Options, native []*surface.Result, remaining *int64) error {
	i := len(b.Items)
	raw, err := rawFile(opt.Files[i])
	if err != nil {
		return err
	}
	it.SHA256, err = writeHashed(filepath.Join(it.Directory, "original.bin"), func(w io.Writer) error { _, e := w.Write(raw); return e })
	if err != nil {
		return err
	}
	target := opt.Attachments[i+1]
	if screenshotInput(raw, it.File) {
		if target != 0 {
			ref := b.Items[target-1]
			if ref.Data == nil || ref.Screenshot != nil || ref.Error != "" {
				return errors.New("只可手动关联到前面的有效文字记录")
			}
		}
		shot, e := readScreenshot(raw, it.Directory, remaining)
		if e != nil {
			return e
		}
		shot.RelatedRecord = target
		it.Screenshot = shot
		it.Data = &Data{Tool: "未核实", ToolBasis: "unverified"}
		switch opt.Format {
		case "hdtune":
			it.Data.Tool, it.Data.ToolBasis = "HD Tune", "specified"
		case "victoria":
			it.Data.Tool, it.Data.ToolBasis = "Victoria", "specified"
		}
		it.Notes = append(it.Notes, "用户提供的截图，来源、设备身份及测量结果未经核实。未从图像提取数值或生成等级。")
		if it.Data.ToolBasis == "specified" {
			it.Notes = append(it.Notes, "工具名称由导入者指定。")
		}
		return nil
	}
	if target != 0 {
		return errors.New("关联项必须是 PNG 或 JPEG 截图")
	}
	it.Data, err = Parse(raw, opt.Format)
	if err != nil {
		return err
	}
	it.compare(native)
	return nil
}

func Run(ctx context.Context, opt Options) (*Batch, error) {
	if opt.Format == "" {
		opt.Format = "auto"
	}
	if opt.Format != "auto" && opt.Format != "hdtune" && opt.Format != "victoria" {
		return nil, errors.New("格式仅支持 auto、hdtune 或 victoria")
	}
	if strings.TrimSpace(opt.Output) == "" || len(opt.Files) == 0 || len(opt.Files) > 256 || len(opt.Native) > 256 {
		return nil, errors.New("需要 --output 新目录和 1–256 份报告，最多 256 份原生对照")
	}
	for screenshot, target := range opt.Attachments {
		if screenshot > len(opt.Files) || target < 1 || target >= screenshot {
			return nil, errors.New("截图和报告序号必须来自本次输入，先列报告，再列截图")
		}
	}
	native := make([]*surface.Result, 0, len(opt.Native))
	for _, path := range opt.Native {
		r, err := surface.Load(path)
		if err != nil {
			return nil, fmt.Errorf("原生对照 %s 无效: %w", path, err)
		}
		if len(r.ID) > 512 || len(r.Source) > 4096 {
			return nil, errors.New("原生对照编号或来源过长")
		}
		native = append(native, r)
	}
	dst, err := filepath.Abs(opt.Output)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return nil, err
	}
	if err = os.Mkdir(dst, 0700); err != nil {
		return nil, err
	}
	guard, err := surface.WatchDirectory(dst)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	b := &Batch{Schema: "data-recovery.external/v1", Output: dst, Status: "running"}
	var issues []error
	remaining := int64(maxBatchPixels)
	for i, p := range opt.Files {
		if err = ctx.Err(); err != nil {
			issues = append(issues, err)
			break
		}
		if err = guard.Check(); err != nil {
			return b, err
		}
		it := Item{File: filepath.Base(p), Directory: filepath.Join(dst, fmt.Sprintf("%03d", i+1))}
		if err = os.Mkdir(it.Directory, 0700); err != nil {
			return b, err
		}
		if err = b.read(&it, opt, native, &remaining); err != nil {
			it.Error = err.Error()
			issues = append(issues, fmt.Errorf("%s: %w", it.File, err))
		}
		if err = surface.SaveJSON(filepath.Join(it.Directory, "external.json"), it); err != nil {
			return b, err
		}
		b.Items = append(b.Items, it)
	}
	if err = guard.Check(); err != nil {
		return b, err
	}
	html := filepath.Join(dst, "summary.html")
	if b.HTMLSHA256, err = writeHashed(html, func(w io.Writer) error { return report.Execute(w, b) }); err != nil {
		issues = append(issues, err)
	} else if opt.PDF && ctx.Err() == nil {
		if err = surface.PrintPDF(ctx, html, filepath.Join(dst, "summary.pdf")); err == nil {
			var root *os.Root
			root, err = os.OpenRoot(dst)
			if err == nil {
				b.PDFSHA256, err = archiveDigest(root, "summary.pdf", maxReport, nil)
				_ = root.Close()
			}
		}
		issues = append(issues, err)
	}
	b.Status = "complete"
	err = errors.Join(issues...)
	if err != nil {
		b.Status = "failed"
		b.Error = err.Error()
	}
	if e := guard.Check(); e != nil {
		return b, e
	}
	var e error
	if b.IndexSHA256, e = writeHashed(filepath.Join(dst, "index.json"), func(w io.Writer) error { return json.NewEncoder(w).Encode(b) }); e != nil {
		return b, errors.Join(err, e)
	}
	if err != nil {
		return b, fmt.Errorf("导入存在错误，请查看 %s: %w", filepath.Join(dst, "index.json"), err)
	}
	return b, nil
}
