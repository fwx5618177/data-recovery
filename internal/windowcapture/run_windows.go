package windowcapture

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"data-recovery/scripts"
	"golang.org/x/sys/windows"
)

func invoke(ctx context.Context, args []string, launch bool) ([]byte, error) {
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return nil, err
	}
	pwsh := filepath.Join(programFiles, "PowerShell", "7", "pwsh.exe")
	if _, err = os.Stat(pwsh); err != nil {
		return nil, fmt.Errorf("需要 PowerShell 7.2+ (%s)", pwsh)
	}
	dir, err := os.MkdirTemp("", "dr-capture-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "capture.ps1")
	// Keep the file locked against replacement and writes until pwsh exits.
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE, windows.FILE_SHARE_READ, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if _, err = file.WriteString(scripts.Capture); err != nil {
		file.Close()
		return nil, err
	}
	if err = file.Close(); err != nil {
		return nil, err
	}
	handle, err = windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != scripts.Capture {
		return nil, errors.New("采集脚本校验失败")
	}
	opts := []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-File", path}
	// #nosec G204 -- fixed Program Files executable and embedded script with discrete arguments
	cmd := exec.CommandContext(ctx, pwsh, append(opts, args...)...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var job windows.Handle
	if !launch {
		job, err = windows.CreateJobObject(nil, nil)
		if err != nil {
			return nil, err
		}
		defer func() { _ = windows.CloseHandle(job) }()
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
			return nil, err
		}
		cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	if !launch {
		// #nosec G115 -- Windows PIDs are DWORDs
		p, e := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
		if e == nil {
			e = windows.AssignProcessToJobObject(job, p)
			_ = windows.CloseHandle(p)
		}
		if e != nil || ctx.Err() != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, errors.Join(e, ctx.Err())
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 2048 {
			msg = msg[len(msg)-2048:]
		}
		return nil, fmt.Errorf("%w %s", err, msg)
	}
	return stdout.Bytes(), nil
}
