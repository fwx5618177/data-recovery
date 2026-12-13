package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"data-recovery/internal/surfacebatch"
)

func controlTask(name, dir string) (any, error) { return surfacebatch.Control(name, dir) }

type backgroundJob struct {
	Args          []string
	Authorization *surfacebatch.Authorization `json:",omitempty"`
}

func launch(args []string) (any, error) {
	return backgroundJob{Args: args}.launch()
}

// A detached child runs the same validated command as the foreground CLI.
// Only acknowledge an exclusively created directory carrying this child's ID.
func (job backgroundJob) launch() (any, error) {
	p, err := job.parse(false)
	if err != nil {
		return nil, err
	}
	if _, e := os.Lstat(p.Root); !os.IsNotExist(e) {
		return nil, errors.New("任务目录必须是新目录")
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	id := surfacebatch.NewTaskID()
	// Do not leak source paths and serials via the process argument list.
	payload, err := json.Marshal(job)
	if err != nil || len(payload) > 1<<20 {
		return nil, errors.New("后台任务参数超长")
	}
	cmd := exec.Command(exe, "surface")
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Env = append(os.Environ(), "DR_SURFACE_JOB_ID="+id)
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	for {
		if info, e := surfacebatch.Status(p.Root); e == nil && info.ID == id {
			return info, nil
		}
		select {
		case err := <-done:
			if info, e := surfacebatch.Status(p.Root); e == nil && info.ID == id {
				return info, nil
			}
			return nil, fmt.Errorf("后台任务未初始化: %v", err)
		case <-deadline.C:
			_ = cmd.Process.Kill()
			<-done
			return nil, errors.New("后台任务未及时初始化，已停止")
		case <-time.After(40 * time.Millisecond):
		}
	}
}
