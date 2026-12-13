package disk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"
)

// APFS exposes synthesized /dev/diskN devices. Compare each container's
// underlying physical stores, including Fusion Drive containers.
func physicalDisksOverlap(source, target string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/diskutil", "apfs", "list", "-plist").Output()
	if err != nil {
		return false, err
	}
	convert := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "-")
	convert.Stdin = bytes.NewReader(data)
	data, err = convert.Output()
	if err != nil {
		return false, err
	}
	return apfsStoresOverlap(data, source, target)
}

func apfsStoresOverlap(data []byte, source, target string) (bool, error) {
	var list struct {
		Containers []struct {
			ContainerReference string
			PhysicalStores     []struct{ DeviceIdentifier string }
		}
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return false, err
	}
	if list.Containers == nil {
		return false, fmt.Errorf("缺少 APFS 容器信息")
	}
	stores := map[string][]string{source: {source}, target: {target}}
	for _, container := range list.Containers {
		if container.ContainerReference == "" {
			return false, fmt.Errorf("缺少 APFS 容器标识")
		}
		disk := normalizeUnixDiskDevice(container.ContainerReference)
		if disk != source && disk != target {
			continue
		}
		if len(container.PhysicalStores) == 0 {
			return false, fmt.Errorf("找不到 %s 的 APFS 物理存储", disk)
		}
		for _, store := range container.PhysicalStores {
			if store.DeviceIdentifier == "" {
				return false, fmt.Errorf("APFS 物理存储标识为空")
			}
			stores[disk] = append(stores[disk], normalizeUnixDiskDevice(store.DeviceIdentifier))
		}
	}
	for _, a := range stores[source] {
		for _, b := range stores[target] {
			if a == b {
				return true, nil
			}
		}
	}
	return false, nil
}
