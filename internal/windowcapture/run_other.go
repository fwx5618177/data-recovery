//go:build !windows

package windowcapture

import (
	"context"
	"errors"
)

func invoke(context.Context, []string, bool) ([]byte, error) {
	return nil, errors.New("需 Windows 交互桌面与 PowerShell 7.2+，已有报告可用 surface-import 离线导入")
}

func RunHDTune(context.Context, HDTuneRequest, string) (*HDTuneResult, error) {
	return nil, errors.New("自动启动只读检测需 Windows 交互桌面、PowerShell 7.2+ 及 HD Tune Pro 6.00/6.10")
}
