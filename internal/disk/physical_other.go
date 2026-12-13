//go:build !windows && !linux && !darwin

package disk

import "fmt"

func physicalDisksOverlap(source, target string) (bool, error) {
	return false, fmt.Errorf("当前系统不支持物理盘映射")
}
