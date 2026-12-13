package disk

import (
	"fmt"
	"os"
	"path/filepath"
)

// A mounted dm/LVM/MD volume can span several drives. Resolve the backing
// devices via sysfs before comparing them to the source device.
func physicalDisksOverlap(source, target string) (bool, error) {
	return linuxDisksOverlap("/sys/class/block", source, target)
}

func linuxDisksOverlap(sysfs, source, target string) (bool, error) {
	disks := func(name string) (map[string]bool, error) {
		visited := map[string]bool{}
		var visit func(string) error
		visit = func(n string) error {
			if visited[n] {
				return nil
			}
			visited[n] = true
			dir := filepath.Join(sysfs, n)
			if _, err := os.Stat(filepath.Join(dir, "partition")); err == nil {
				resolved, err := filepath.EvalSymlinks(dir)
				if err != nil {
					return err
				}
				return visit(filepath.Base(filepath.Dir(resolved)))
			} else if !os.IsNotExist(err) {
				return err
			}
			children, err := os.ReadDir(filepath.Join(dir, "slaves"))
			if err != nil {
				return err
			}
			for _, child := range children {
				if err := visit(child.Name()); err != nil {
					return err
				}
			}
			return nil
		}
		if err := visit(filepath.Base(name)); err != nil {
			return nil, fmt.Errorf("无法解析设备 %s: %w", name, err)
		}
		return visited, nil
	}
	src, err := disks(source)
	if err != nil {
		return false, err
	}
	out, err := disks(target)
	if err != nil {
		return false, err
	}
	for name := range src {
		if out[name] {
			return true, nil
		}
	}
	return false, nil
}
