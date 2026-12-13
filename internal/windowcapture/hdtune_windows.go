package windowcapture

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"data-recovery/internal/disk"
	"data-recovery/internal/storageplan"
	"golang.org/x/sys/windows"
)

type hdWindows struct {
	HDTuneRequest
	held []*os.File
}

func (w *hdWindows) close() {
	for _, f := range w.held {
		_ = f.Close()
	}
}

// Keep directory entries from being renamed between checks and execution.
// The vendor accepts a path, not a file handle, so require a private folder.
func (w *hdWindows) pin(path string, directory bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access, share, flags := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ), uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if directory {
		access = windows.FILE_READ_ATTRIBUTES
		share |= windows.FILE_SHARE_WRITE
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
	}
	handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(handle), path)
	w.held = append(w.held, f)
	var st windows.ByHandleFileInformation
	if err = windows.GetFileInformationByHandle(handle, &st); err != nil {
		return nil, err
	}
	const forbidden = windows.FILE_ATTRIBUTE_REPARSE_POINT | windows.FILE_ATTRIBUTE_OFFLINE | windows.FILE_ATTRIBUTE_RECALL_ON_OPEN | windows.FILE_ATTRIBUTE_RECALL_ON_DATA_ACCESS
	if st.FileAttributes&forbidden != 0 || (st.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != directory {
		return nil, errors.New("不支持链接、离线文件或云占位符")
	}
	return f, nil
}

func (w *hdWindows) pinParents(path string) error {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || strings.ContainsAny(path[2:], ":/") || filepath.Clean(path) != path {
		return errors.New("需要无别名和备用数据流的本地盘路径")
	}
	parent := volume + `\`
	drive, err := windows.UTF16PtrFromString(parent)
	if err != nil {
		return err
	}
	if kind := windows.GetDriveType(drive); kind != windows.DRIVE_FIXED && kind != windows.DRIVE_REMOVABLE {
		return errors.New("不支持网络盘或虚拟映射路径")
	}
	for _, part := range strings.Split(filepath.Dir(path)[len(parent):], `\`) {
		if part == "" {
			continue
		}
		parent = filepath.Join(parent, part)
		if _, err = w.pin(parent, true); err != nil {
			return err
		}
	}
	return nil
}

func (w *hdWindows) lockOutput(root *os.Root) error {
	f, err := w.pin(w.Output, true)
	if err != nil {
		return err
	}
	got, err := f.Stat()
	if err != nil {
		return err
	}
	want, err := root.Stat(".")
	if err != nil || !os.SameFile(got, want) {
		return errors.New("HD Tune 输出目录发生替换")
	}
	return nil
}

func noExistingHD() error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		exe := windows.UTF16ToString(e.ExeFile[:])
		if strings.EqualFold(exe, "HDTunePro.exe") || strings.EqualFold(exe, "HDTune.exe") {
			return errors.New("已有 HD Tune 进程，请使用 surface-capture 采集现有窗口或结束该任务后再试")
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return err
	}
	return nil
}

func (w *hdWindows) probe(ctx context.Context, args []string) error {
	if err := noExistingHD(); err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	// #nosec G204 -- hash-locked local executable and fixed Info parameters.
	cmd := exec.CommandContext(probe, w.Executable, args...)
	cmd.Dir = filepath.Dir(w.Executable)
	return cmd.Run()
}

func (w *hdWindows) start(args []string) (int, <-chan struct{}, error) {
	if err := noExistingHD(); err != nil {
		return 0, nil, err
	}
	// #nosec G204 -- hash-locked local executable and fixed ErrorScan parameters.
	cmd := exec.Command(w.Executable, args...)
	cmd.Dir = filepath.Dir(w.Executable)
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	return cmd.Process.Pid, exited, nil
}

func (w *hdWindows) capture(ctx context.Context, r Request, approval string) (*Operation, error) {
	return Run(ctx, r, approval)
}

func RunHDTune(ctx context.Context, r HDTuneRequest, approval string) (*HDTuneResult, error) {
	if err := r.valid(); err != nil {
		return nil, err
	}
	w := &hdWindows{HDTuneRequest: r}
	defer w.close()
	for _, path := range []string{r.Executable, r.Output} {
		if err := w.pinParents(path); err != nil {
			return nil, err
		}
	}
	f, err := w.pin(r.Executable, false)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil || !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), r.SHA256) {
		return nil, errors.New("HD Tune Pro 程序摘要不一致")
	}
	op, err := Run(ctx, Request{Tool: "HDTune", Launch: r.Executable, Expected: r.SHA256}, "")
	if err != nil {
		return nil, err
	}
	dir, binding, err := storageplan.PreviewDestination(r.Output)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(dir, r.Output) {
		return nil, errors.New("需要规范化的本地输出路径")
	}
	r.Output, w.Output = dir, dir
	job, err := r.preview(op.Plan, binding)
	if err != nil || approval == "" {
		return job, err
	}
	if approval != job.Approval {
		return nil, errors.New("请重新核对 HD Tune 自动检测计划")
	}
	if err = job.execute(ctx, approval, w); err != nil {
		job.Status, job.Error = "failed", err.Error()
		if ctx.Err() != nil {
			job.Status = "cancelled"
		}
	}
	return job, err
}

func (r HDTuneRequest) checkDisk(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	src := `\\.\PhysicalDrive` + strconv.Itoa(r.Physical)
	if err := disk.ValidateOutputPath(src, r.Output); err != nil {
		return err
	}
	h, err := disk.QuerySmart(ctx, src)
	if err != nil || h == nil || !h.Available || h.Serial != r.Serial || h.HasCriticalIssue() {
		return errors.New("无法通过 Windows SMART 核对目标盘序列号或存在严重健康风险，停止自动检测")
	}
	return ctx.Err()
}
