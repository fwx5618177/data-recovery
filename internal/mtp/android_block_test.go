package mtp

import (
	"errors"
	"os/exec"
	"testing"
)

func TestIsRooted_NoAdb(t *testing.T) {
	toolPath(t)
	got, err := IsRooted(t.Context(), "any-serial")
	if got || !errors.Is(err, ErrAdbNotInstalled) {
		t.Errorf("无 adb 时应返回 (false, ErrAdbNotInstalled), got (%v, %v)", got, err)
	}
}

func TestListPartitions_NoAdb(t *testing.T) {
	toolPath(t)
	parts, err := ListPartitions(t.Context(), "any-serial")
	if !errors.Is(err, ErrAdbNotInstalled) || len(parts) != 0 {
		t.Errorf("无 adb 时应返回 ErrAdbNotInstalled, got %+v, %v", parts, err)
	}
}

func TestListPartitions_NoDevice(t *testing.T) {
	toolPath(t, "adb")
	parts, err := ListPartitions(t.Context(), "disconnected")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 42 || len(parts) != 0 {
		t.Fatalf("expected disconnected device error, got %+v, %v", parts, err)
	}
	parts, err = ListPartitions(t.Context(), "unprivileged")
	if !errors.Is(err, ErrNotRooted) || len(parts) != 0 {
		t.Fatalf("expected denied access to return ErrNotRooted, got %+v, %v", parts, err)
	}
}

func TestPullViaRecoveryMode_NotEmpty(t *testing.T) {
	s := PullViaRecoveryMode()
	if len(s) < 100 {
		t.Errorf("Recovery mode 文档太短: %d 字符", len(s))
	}
}
