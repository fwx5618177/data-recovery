package updater

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type imageStamp struct {
	info       os.FileInfo
	content    string
	executable string
}

func (s imageStamp) path(base string) string {
	if s.executable == "" {
		return base
	}
	return filepath.Join(base, s.executable)
}

func (s imageStamp) matches(base, product string) bool {
	current, err := stamp(base, product)
	return err == nil && os.SameFile(s.info, current.info) && s.content == current.content && s.executable == current.executable
}

// Check the whole macOS bundle, not just the Mach-O entry point. Changing a
// resource after extraction must also invalidate this transaction.
func stamp(path, product string) (imageStamp, error) {
	var s imageStamp
	st, err := os.Lstat(path)
	if err != nil || !payloadPath(path) || !permittedInstallation(path) {
		return s, errUnsafePath
	}
	s.info = st
	if !inBundle(product) {
		if !st.Mode().IsRegular() || runtime.GOOS != "windows" && st.Mode()&0100 == 0 {
			return s, errUnsafePath
		}
		f, e := payloadOpen(path)
		if e != nil {
			return s, e
		}
		defer f.Close()
		// On Windows Lstat resolves IDs lazily by name. Pin the open file's
		// identity and hash the very same handle before any exchange.
		info, e := f.Stat()
		if e != nil || !os.SameFile(st, info) {
			return s, errUnsafePath
		}
		s.info = info
		s.content, _, err = payloadHash(context.Background(), f)
		return s, err
	}
	if !st.IsDir() || !strings.HasSuffix(path, ".app") {
		return s, errUnsafePath
	}
	sum := sha256.New()
	var count int
	var size int64
	err = filepath.WalkDir(path, func(name string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		count++
		fi, e := d.Info()
		if e != nil || count > 8192 || (!fi.IsDir() && !fi.Mode().IsRegular()) || fi.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 {
			return errUnsafePath
		}
		rel, e := filepath.Rel(path, name)
		if e != nil {
			return e
		}
		fmt.Fprintf(sum, "%q/%o/%d:", rel, fi.Mode(), fi.Size())
		if fi.IsDir() {
			return nil
		}
		size += fi.Size()
		if size > maxPayloadBytes || size < 0 {
			return errUnsafePath
		}
		if filepath.Dir(rel) == filepath.Join("Contents", "MacOS") {
			if s.executable != "" || fi.Mode()&0100 == 0 || d.Name() != "DataRecovery" && d.Name() != "data-recovery" {
				return errUnsafePath
			}
			s.executable = rel
		}
		if fi.Size() == 0 {
			return nil
		}
		f, e := payloadOpen(name)
		if e != nil {
			return e
		}
		defer f.Close()
		n, e := io.Copy(sum, io.LimitReader(f, fi.Size()+1))
		if e != nil || n != fi.Size() {
			return errUnsafePath
		}
		return nil
	})
	if err != nil || s.executable == "" {
		return s, errUnsafePath
	}
	s.content = fmt.Sprintf("%x", sum.Sum(nil))
	return s, nil
}

func (j job) paths(self string) (target, run string, err error) {
	run = filepath.Dir(self)
	workspace := filepath.Dir(run)
	parent := filepath.Dir(workspace)
	if filepath.Base(self) != helperFilename() || !strings.HasPrefix(filepath.Base(run), "run-") ||
		!filepath.IsLocal(j.Name) || filepath.Base(j.Name) != j.Name || j.Name == "." || strings.ContainsAny(j.Name, "/\\:\r\n") ||
		strings.HasSuffix(j.Name, ".") || strings.HasSuffix(j.Name, " ") ||
		workspace != j.workspace(parent) || !protectedParent(parent) || !protectedParent(workspace) || !protectedParent(run) {
		return "", "", errUnsafePath
	}
	return filepath.Join(parent, j.Name), run, nil
}

func executeJob(product string) error {
	var j job
	if !validProduct(product) || json.NewDecoder(io.LimitReader(os.Stdin, 4096)).Decode(&j) != nil ||
		j.Product != product || j.Parent <= 1 || j.Parent != os.Getppid() || !hexDigest.MatchString(j.Choice) {
		return errInvalidUpdate
	}
	self, err := executablePath()
	if err != nil {
		return err
	}
	target, run, err := j.paths(self)
	if err != nil {
		return err
	}
	var restart func()
	defer func() {
		if restart != nil {
			restart()
		}
	}()
	unlock, err := lockUpdate(product, "install.lock")
	if err != nil {
		return err
	}
	defer unlock()
	// Even two instances using distinct configuration directories cannot
	// simultaneously swap the same installation.
	release, err := lockInDirectory(filepath.Dir(run), "target.lock")
	if err != nil {
		return err
	}
	defer release()
	original, err := stamp(target, product)
	if err != nil {
		return err
	}
	hash, err := executableHash(original.path(target))
	if err != nil {
		return err
	}
	own, err := executableHash(self)
	if err != nil || hash != own {
		return errUnsafePath
	}
	p, err := j.candidate()
	if err != nil {
		return err
	}
	stage := filepath.Join(run, "stage")
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	path, err := ExtractPackage(*p, stage)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(stage, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) || !payloadPath(path) {
		return errUnsafePath
	}
	if err = setInstallPermissions(original, path); err != nil {
		return err
	}
	next, err := stamp(path, product)
	if err != nil {
		return err
	}
	state, err := getInstallation(product)
	if err != nil {
		return err
	}
	if err = state.record(*p, "installing"); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Remove(self)
	}
	if err = json.NewEncoder(os.Stdout).Encode("ready"); err != nil {
		return err
	}
	if err = j.waitAndInstall(target, path, original, next, *p, &state); err != nil {
		if product == "desktop" && parentGone(j.Parent) && state.Last.Status != "rollback-failed" {
			restart = func() {
				if !original.matches(target, product) {
					return
				}
				cmd := exec.Command(original.path(target)) // #nosec G204 -- restored original, verified above
				cmd.Dir = filepath.Dir(target)
				cmd.Env = append(os.Environ(), "DATA_RECOVERY_NO_AUTO_UPDATE=1")
				if cmd.Start() == nil {
					_ = cmd.Process.Release()
				}
			}
		}
		if state.Last.Status == "installing" {
			_ = state.record(*p, "failed")
		}
		if product == "desktop" {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = (Client{Product: product}).Flush(ctx)
		}
		return err
	}
	return nil
}

func (j job) waitAndInstall(target, stage string, old, next imageStamp, p Pending, state *installation) error {
	deadline := time.Now().Add(time.Minute)
	for !parentGone(j.Parent) {
		if time.Now().After(deadline) {
			return errors.New("原进程未退出，取消安装")
		}
		time.Sleep(100 * time.Millisecond)
	}
	release, err := lockUpdate(p.Product, "client.lock")
	if err != nil {
		return err
	}
	defer release()
	if _, err = j.candidate(); err != nil {
		return err
	}
	// Consume this exact pending selection before invoking the new process.
	// Neither a failed probe nor a subsequent launch may replay it.
	if err = ClearPendingFor(p.Product); err != nil {
		return err
	}
	return activate(target, stage, old, next, p, state, func(exe string) error {
		return checkLaunch(exe, p.Product, p.Version, 45*time.Second, 5*time.Second)
	})
}

// The signed extraction and the running installation have independently
// pinned identities. Exchange keeps the original as the exact backup; no
// downloaded archive is ever copied over a running executable.
func activate(target, stage string, old, next imageStamp, p Pending, state *installation, launch func(string) error) error {
	if !protectedParent(filepath.Dir(target)) || !old.matches(target, p.Product) || !next.matches(stage, p.Product) {
		return errUnsafePath
	}
	if err := exchangeProgram(target, stage); err != nil {
		return err
	}
	var err error
	if !next.matches(target, p.Product) || !old.matches(stage, p.Product) {
		err = errUnsafePath
	} else {
		err = launch(next.path(target))
	}
	if err == nil {
		retired := state.Previous
		if err = state.record(p, "installed"); err != nil {
			return err
		}
		_ = retireDownloadedPackage(retired)
		return nil
	}
	// Never overwrite an unrelated replacement, even during rollback.
	if !next.matches(target, p.Product) || !old.matches(stage, p.Product) || exchangeProgram(target, stage) != nil || !old.matches(target, p.Product) {
		return errors.Join(err, errors.New("自动还原失败，已保留原始备份"), state.record(p, "rollback-failed"))
	}
	if e := state.record(p, "rolled-back"); e != nil {
		return errors.Join(err, e)
	}

	return err
}

// A regular launch while a live helper is switching binaries would be unsafe.
// The OS releases the lock on process death. An orphaned status alone cannot
// indefinitely prevent a user from starting a known working installation.
func launchGuard(product string) error {
	if !validProduct(product) {
		return errInvalidUpdate
	}
	base, err := configDir()
	if err != nil {
		return nil
	}
	path := filepath.Join(base, "data-recovery", "updates-v2", product, "install.lock")
	if _, err = os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	unlock, err := lockUpdate(product, "install.lock")
	if err != nil {
		return err
	}
	unlock()
	return nil
}
