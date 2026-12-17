package disk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"data-recovery/internal/types"
	"howett.net/plist"
)

// Query only IOMedia metadata. Merely opening the home page must not try to
// open every raw disk, require admin rights, or infer removability from diskN.
func listDrivesPlatform() ([]*types.DriveInfo, error) {
	if os.Getenv("DATA_RECOVERY_DEV_MODE") == "1" {
		return []*types.DriveInfo{{Name: "[DEV-MODE] 物理盘枚举已跳过", SizeHuman: "—", DriveType: "dev-placeholder"}}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-a", "-r", "-c", "IOMedia", "-d", "1").Output()
	if err != nil {
		return nil, fmt.Errorf("读取 IOMedia 清单失败: %w", err)
	}
	return parseMedia(data)
}

func parseMedia(data []byte) ([]*types.DriveInfo, error) {
	var records []struct {
		Name      string `plist:"BSD Name"`
		Whole     bool
		Size      int64
		Removable bool
		Ejectable bool
	}
	if _, err := plist.Unmarshal(data, &records); err != nil {
		return nil, err
	}
	if records == nil {
		return nil, errors.New("磁盘清单为空")
	}
	drives := make([]*types.DriveInfo, 0, len(records))
	for _, r := range records {
		name := r.Name
		n, err := strconv.ParseUint(strings.TrimPrefix(name, "disk"), 10, 32)
		if !r.Whole || err != nil || name != "disk"+strconv.FormatUint(n, 10) || r.Size < 0 {
			continue
		}
		drives = append(drives, &types.DriveInfo{
			Path: "/dev/" + name, Name: "磁盘 " + name, Size: r.Size, SizeHuman: types.FormatSize(r.Size), DriveType: "physical", IsRemovable: r.Removable || r.Ejectable,
		})
	}
	sort.Slice(drives, func(i, j int) bool {
		a, b := drives[i].Path, drives[j].Path
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	return drives, nil
}
