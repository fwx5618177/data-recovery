//go:build !windows

package desktoptools

import (
	"context"
	"errors"
	"io"
	"os"
)

var errPlatform = errors.New("受控 WinGet 安装仅支持 Windows")

func openInstaller() (*os.File, error) { return nil, errPlatform }

func run(context.Context, string, []string, io.Writer) error { return errPlatform }
