//go:build !darwin && !windows && !linux

package volumeload

import (
	"context"
	"os"
)

func resolvePlatform(context.Context, string, os.FileInfo) (source, error) {
	return source{}, errUnavailable
}
