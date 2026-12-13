package appcore

import (
	"fmt"
	"sync/atomic"
	"time"

	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

// RecoveryTaskStatus is a value snapshot. Sequence prevents late IPC responses from
// replacing newer events. Only the terminal snapshot carries the file records.
type RecoveryTaskStatus struct {
	ID          string                         `json:"id"`
	Sequence    uint64                         `json:"sequence"`
	State       string                         `json:"state"`
	Progress    types.RecoveryProgress         `json:"progress"`
	Records     []*recovery.FileRecoveryRecord `json:"records,omitempty"`
	Error       string                         `json:"error,omitempty"`
	EvidenceDir string                         `json:"evidenceDir,omitempty"`
}

type recoveryTask struct {
	RecoveryTaskStatus
	legacy bool
	done   chan struct{}
}

func (t *recoveryTask) active() bool {
	return t != nil && (t.State == "running" || t.State == "stopping" || t.State == "finalizing")
}

var recoverySequence atomic.Uint64

func (a *App) GetRecoveryTask(id string) *RecoveryTaskStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.recoveryTask == nil || a.recoveryTask.ID != id {
		return nil
	}
	s := a.recoveryTask.RecoveryTaskStatus
	return &s
}

// StopRecoveryTask targets one task even if the request arrives after a restart.
func (a *App) StopRecoveryTask(id string) {
	a.stopRecoveryTask(id, false)
}

func (a *App) stopRecoveryTask(id string, anyTask bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.recoveryTask
	if t != nil && t.State == "running" && (anyTask || t.ID == id) {
		t.State = "stopping"
		t.Sequence++
		a.engine.StopRecovery()
	}
}

func (a *App) StartRecoveryTask(ids []string, out string, sameDisk, exif bool) (string, error) {
	return a.launchRecovery(ids, out, recovery.RecoverOptions{AllowSameDisk: sameDisk, ArchiveByExifDate: exif}, false)
}

func (a *App) launchRecovery(ids []string, out string, opts recovery.RecoverOptions, legacy bool) (string, error) {
	a.scanLifecycle.Lock()
	defer a.scanLifecycle.Unlock()
	if len(ids) == 0 {
		return "", fmt.Errorf("未选择任何文件进行恢复")
	}
	if out == "" {
		return "", fmt.Errorf("未指定输出目录")
	}
	if !opts.AllowSameDisk {
		if err := a.engine.ValidateRecoveryTarget(out); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	if a.installing {
		a.mu.Unlock()
		return "", errUpdateBusy
	}
	if a.surfaceTask.active() {
		a.mu.Unlock()
		return "", fmt.Errorf("扫盘任务进行中，请先停止扫盘")
	}
	if a.recoveryTask.active() {
		a.mu.Unlock()
		return "", fmt.Errorf("已有恢复任务正在进行中")
	}
	t := &recoveryTask{legacy: legacy, done: make(chan struct{}), RecoveryTaskStatus: RecoveryTaskStatus{
		ID: fmt.Sprintf("recovery-%d", recoverySequence.Add(1)), State: "running",
		Progress: types.RecoveryProgress{Total: len(ids)},
	}}
	a.recoveryTask = t
	source := a.currentDrive.Path
	a.mu.Unlock()
	go a.runRecoveryTask(t, ids, out, source, opts)
	return t.ID, nil
}

func (a *App) runRecoveryTask(t *recoveryTask, ids []string, out, source string, opts recovery.RecoverOptions) {
	defer close(t.done)
	started := time.Now().UTC()
	result, err := a.engine.RecoverWithOptions(ids, out, opts, recovery.RecoverCallbacks{OnProgress: func(p types.RecoveryProgress) {
		a.mu.Lock()
		t.Sequence++
		t.Progress = p
		status := t.RecoveryTaskStatus
		a.mu.Unlock()
		// Stop can have arrived while the engine was still opening its reader.
		if status.State == "stopping" {
			a.engine.StopRecovery()
		}
		if t.legacy {
			a.emitEvent("recovery:progress", p)
		} else {
			a.emitEvent("recovery:task", status)
		}
	}})
	var evidenceDir string
	if err == nil && result.Succeeded == 0 && result.Partial == 0 {
		err = fmt.Errorf("未恢复任何文件，失败 %d 个，跳过 %d 个，请核对逐文件记录", result.Failed, result.Skipped)
	}
	if err == nil && (result.Succeeded > 0 || result.Partial > 0) {
		a.mu.Lock()
		t.Sequence++
		t.State = "finalizing"
		t.Progress.CurrentFile = "正在校验恢复文件并生成取证包"
		status := t.RecoveryTaskStatus
		a.mu.Unlock()
		if t.legacy {
			a.emitEvent("recovery:progress", status.Progress)
		} else {
			a.emitEvent("recovery:task", status)
		}
		evidenceDir, err = a.runForensicsPostProcess(out, result, source, started)
		if err != nil {
			err = fmt.Errorf("恢复文件已保留，取证附件生成失败: %w", err)
		}
	}
	a.mu.Lock()
	t.Sequence++
	t.EvidenceDir = evidenceDir
	if result != nil {
		t.Records = result.Records
	}
	if err != nil {
		t.Error = err.Error()
		if t.State == "stopping" && result == nil {
			t.State = "cancelled"
			if t.Progress.Current > 0 {
				t.Records = a.engine.GetLastRecoveryResult()
			}
		} else {
			t.State = "failed"
		}
	} else {
		t.State = "completed"
	}
	status := t.RecoveryTaskStatus
	a.mu.Unlock()
	if !t.legacy {
		a.emitEvent("recovery:task", status)
	} else if err != nil {
		a.emitEvent("recovery:error", err.Error())
	} else {
		a.emitEvent("recovery:completed", result)
	}
}

func (a *App) shutdownRecovery() {
	a.mu.Lock()
	t := a.recoveryTask
	a.mu.Unlock()
	if t != nil && t.done != nil {
		a.StopRecoveryTask(t.ID)
		<-t.done
	}
}
