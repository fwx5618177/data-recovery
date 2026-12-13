package volumeload

import (
	"context"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// PDH uses English counter paths regardless of the installed display language.
// https://learn.microsoft.com/windows/win32/api/pdh/nf-pdh-pdhaddenglishcounterw
var (
	pdh        = windows.NewLazySystemDLL("pdh.dll")
	openQuery  = pdh.NewProc("PdhOpenQueryW")
	addEnglish = pdh.NewProc("PdhAddEnglishCounterW")
	collect    = pdh.NewProc("PdhCollectQueryData")
	formatted  = pdh.NewProc("PdhGetFormattedCounterValue")
	closeQuery = pdh.NewProc("PdhCloseQuery")
)

func resolvePlatform(_ context.Context, dir string, _ os.FileInfo) (source, error) {
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return source{}, errUnavailable
	}
	var root [1024]uint16
	if windows.GetVolumePathName(path, &root[0], uint32(len(root))) != nil {
		return source{}, errUnavailable
	}
	drive := strings.ToUpper(windows.UTF16ToString(root[:]))
	// Do not substitute the parent's drive for a mounted folder or UNC path.
	if len(drive) != 3 || drive[0] < 'A' || drive[0] > 'Z' || drive[1:] != `:\` {
		return source{}, errUnavailable
	}
	kind := windows.GetDriveType(&root[0])
	if kind != windows.DRIVE_FIXED && kind != windows.DRIVE_REMOVABLE {
		return source{}, errUnavailable
	}
	volume := drive[:2]
	return source{key: volume, device: volume, bus: volumeBus(volume), scope: "volume", measure: func(ctx context.Context) (Reading, error) { return windowsRates(ctx, volume) }}, nil
}

// Optional metadata query. The handle has no data read/write permissions.
func volumeBus(volume string) string {
	name, err := windows.UTF16PtrFromString(`\\.\` + volume)
	if err != nil {
		return ""
	}
	h, err := windows.CreateFile(name, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = windows.CloseHandle(h) }()
	var query [12]byte
	var descriptor [1024]byte
	var n uint32
	const ioctlStorageQueryProperty = 0x002d1400
	if e := windows.DeviceIoControl(h, ioctlStorageQueryProperty, &query[0], 12, &descriptor[0], 1024, &n, nil); e != nil || n < 28 {
		return ""
	}
	return map[byte]string{1: "SCSI", 3: "ATA", 7: "USB", 10: "SAS", 11: "SATA", 12: "SD", 13: "MMC", 17: "NVMe"}[descriptor[24]]
}

func windowsRates(ctx context.Context, drive string) (Reading, error) {
	for _, p := range []*windows.LazyProc{openQuery, addEnglish, collect, formatted, closeQuery} {
		if p.Find() != nil {
			return Reading{}, errUnavailable
		}
	}
	var query uintptr
	if code, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); code != 0 {
		return Reading{}, errUnavailable
	}
	defer func() { _, _, _ = closeQuery.Call(query) }()
	var counters [3]uintptr
	for i, name := range []string{"Disk Read Bytes/sec", "Disk Write Bytes/sec", "% Idle Time"} {
		path, err := windows.UTF16PtrFromString(`\LogicalDisk(` + drive + `)\` + name)
		if err != nil {
			return Reading{}, errUnavailable
		}
		if code, _, _ := addEnglish.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counters[i]))); code != 0 {
			if i != 2 {
				return Reading{}, errUnavailable
			}
			counters[i] = 0
		}
	}
	if code, _, _ := collect.Call(query); code != 0 {
		return Reading{}, errUnavailable
	}
	start := time.Now()
	if err := waitInterval(ctx); err != nil {
		return Reading{}, err
	}
	if code, _, _ := collect.Call(query); code != 0 {
		return Reading{}, errUnavailable
	}
	elapsed := time.Since(start)
	var rates [2]float64
	var busy *float64
	for i, h := range counters {
		if h == 0 {
			if i < 2 {
				return Reading{}, errUnavailable
			}
			continue
		}
		const pdhFmtDouble = 0x200
		var data struct {
			Status uint32
			_      uint32
			Value  float64
		}
		code, _, _ := formatted.Call(h, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&data)))
		if code != 0 || data.Status > 1 {
			if i == 2 {
				continue
			}
			return Reading{}, errUnavailable
		}
		if i == 2 {
			v := 100 - data.Value
			busy = &v
		} else {
			rates[i] = data.Value
		}
	}
	return measured(rates[0], rates[1], busy, elapsed)
}
