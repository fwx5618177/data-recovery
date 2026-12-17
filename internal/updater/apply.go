package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	applyFlag    = "--dr-update-installer-v2"
	oldApplyFlag = "--apply-update"
)

func helperFilename() string {
	if runtime.GOOS == "windows" {
		return "apply.exe"
	}
	return "apply"
}

type job struct {
	Parent   int
	Product  string
	Name     string
	Rollback string
	Choice   string
}

func (j job) workspace(dir string) string {
	key := sha256.Sum256([]byte(j.Product + "\x00" + strings.ToLower(j.Name)))
	return filepath.Join(dir, fmt.Sprintf(".dr-update-%x", key[:12]))
}
func (j job) candidate() (*Pending, error) {
	var p *Pending
	var err error
	if j.Rollback == "previous" {
		p, err = rollbackPackage(j.Product)
	} else {
		p, err = LoadPendingFor(j.Product)
	}
	if err != nil {
		return nil, err
	}
	if p == nil || p.Product != j.Product || j.Rollback != "" && j.Rollback != "previous" {
		return nil, errInvalidUpdate
	}
	b, err := json.Marshal(p)
	if err != nil || j.Choice != "" && fmt.Sprintf("%x", sha256.Sum256(b)) != j.Choice {
		return nil, errInvalidUpdate
	}
	if err = verifyChoice(*p, j.Rollback != ""); err != nil {
		return nil, err
	}
	return p, nil
}

func StartUpdate(product string) error   { return launchInstaller(product, "") }
func StartRollback(product string) error { return launchInstaller(product, "previous") }
func executablePath() (string, error) {
	path, err := os.Executable()
	if err != nil || !payloadPath(path) {
		return "", errUnsafePath
	}
	return filepath.EvalSymlinks(path)
}

func inBundle(product string) bool { return runtime.GOOS == "darwin" && product == "desktop" }

func currentTarget(exe, product string) (string, error) {
	if !inBundle(product) {
		return exe, nil
	}
	dir := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if !strings.HasSuffix(dir, ".app") || filepath.Dir(exe) != filepath.Join(dir, "Contents", "MacOS") {
		return "", errUnsafePath
	}
	return dir, nil
}

func executableHash(path string) (string, error) {
	f, err := payloadOpen(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum, _, err := payloadHash(context.Background(), f)
	return sum, err
}

func copyHelper(exe, dest string) error {
	f, err := payloadOpen(exe)
	if err != nil {
		return err
	}
	defer f.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(f, maxPayloadBytes+1))
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil {
		return err
	}
	current, err := executableHash(exe)
	if err != nil {
		return err
	}
	other, err := executableHash(dest)
	if err != nil || current != other {
		return errUnsafePath
	}
	return nil
}

// Start only an independent copy of the currently running program, never a
// binary from the download directory. The parent exits only after the helper
// has locked the destination, verified the package and staged the new files.
func launchInstaller(product, rollback string) error {
	if !validProduct(product) || InHealthCheck() {
		return errInvalidUpdate
	}
	if e := launchGuard(product); e != nil {
		return e
	}
	exe, err := executablePath()
	if err != nil {
		return err
	}
	target, err := currentTarget(exe, product)
	if err != nil {
		return err
	}
	parent := filepath.Dir(target)
	if !protectedParent(parent) || !permittedInstallation(target) || !permittedInstallation(exe) {
		return errUnsafePath
	}
	j := job{Product: product, Name: filepath.Base(target), Parent: os.Getpid(), Rollback: rollback}
	p, err := j.candidate()
	if err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	j.Choice = fmt.Sprintf("%x", sha256.Sum256(b))
	workspace, err := ensurePrivateDir(j.workspace(parent))
	if err != nil {
		return err
	}
	if !protectedParent(workspace) {
		return errUnsafePath
	}
	run := filepath.Join(workspace, "run-"+rand.Text())
	if err = os.Mkdir(run, 0700); err != nil {
		return err
	}
	started := false
	defer func() {
		if !started {
			_ = os.RemoveAll(run)
		}
	}()
	helper := filepath.Join(run, helperFilename())
	if err = copyHelper(exe, helper); err != nil {
		return err
	}
	cmd := exec.Command(helper, applyFlag) // #nosec G204 -- verified private copy, fixed argument
	cmd.Dir = run
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer input.Close()
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer output.Close()
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if !started {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	if err = json.NewEncoder(input).Encode(j); err != nil {
		return err
	}
	_ = input.Close()
	response := make(chan string, 1)
	go func() {
		var reply string
		if json.NewDecoder(io.LimitReader(output, 8192)).Decode(&reply) != nil {
			reply = "更新助手未能启动"
		}
		response <- reply
	}()
	select {
	case reply := <-response:
		if reply != "ready" {
			return fmt.Errorf("启动安装失败: %s", reply)
		}
	case <-time.After(3 * time.Minute):
		return errors.New("更新包暂存超时，保持原版本")
	}
	started = true
	_ = cmd.Process.Release()
	return nil
}

// RunDesktopHelper keeps privileged and translocated sessions out of
// user update state, including install.lock. Installer-only arguments
// must still fail closed instead of opening an ordinary desktop window.
func RunDesktopHelper(paused bool) (bool, error) {
	if !paused {
		return RunHelper("desktop")
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case applyFlag, oldApplyFlag, healthFlag:
			return true, errUnsafePath
		}
	}
	return false, nil
}

// RunHelper runs before Wails, CLI argument processing, or any elevation.
// Reject legacy flags rather than accepting arbitrary old/new paths.
func RunHelper(product string) (bool, error) {
	if len(os.Args) < 2 {
		err := launchGuard(product)
		return err != nil, err
	}
	switch os.Args[1] {
	case oldApplyFlag:
		return true, errInvalidUpdate
	case healthFlag:
		if len(os.Args) != 2 {
			return true, errInvalidUpdate
		}
		err := prepareHealth(product)
		return err != nil, err
	case applyFlag:
		if len(os.Args) != 2 {
			return true, errInvalidUpdate
		}
		err := executeJob(product)
		if err != nil {
			_ = json.NewEncoder(os.Stdout).Encode(err.Error())
		}
		return true, err
	}
	err := launchGuard(product)
	return err != nil, err
}
