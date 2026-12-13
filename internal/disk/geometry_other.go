//go:build !linux && !darwin && !windows

package disk

import "os"

func deviceGeometry(*os.File) (int, int64) { return 512, 0 }
