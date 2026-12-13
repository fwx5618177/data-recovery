package wish

import (
	"errors"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/targetrecovery"
)

// A drive letter mentioned in prose cannot be resolved to a physical disk
// number. Only an explicit image selection or that exact volume is allowed.
func (p *Plan) Query(source string) (targetrecovery.Query, error) {
	if p.Kind != "recover" {
		return targetrecovery.Query{}, errors.New("需要明确的误删检索任务，未扫描")
	}
	if p.DriveHint != "" && disk.IsDevicePath(source) {
		name := strings.TrimPrefix(strings.TrimPrefix(source, `\\.\`), `\\?\`)
		if !strings.EqualFold(name, p.DriveHint) {
			return targetrecovery.Query{}, errors.New("所选设备与需求中的盘符不一致，请选择该卷或明确指定的镜像")
		}
	}
	return targetrecovery.Query{Keywords: p.Keywords, Extensions: p.Extensions, CreatedYear: p.CreatedYear, DeletedOnly: true}, nil
}
