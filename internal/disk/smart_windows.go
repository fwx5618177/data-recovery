//go:build windows

package disk

import (
	"context"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 原生 SMART：DeviceIoControl + IOCTL_STORAGE_PREDICT_FAILURE +
// SMART_RCV_DRIVE_DATA。不需要 cgo，复用包内已用的 golang.org/x/sys/windows。
//
// 微软 IOCTL（winioctl.h）：
//   IOCTL_STORAGE_PREDICT_FAILURE = 0x002D1100
//     —— 给 PASS/FAIL 预测 + 512 字节 vendor data（SATA 上就是 SMART attribute table）
//   SMART_RCV_DRIVE_DATA          = 0x0007C088
//     —— ATA SMART READ DATA / IDENTIFY DEVICE 命令；用 SENDCMDINPARAMS / SENDCMDOUTPARAMS

const (
	ioctlStoragePredictFailure uint32 = 0x002D1100
	smartRcvDriveData          uint32 = 0x0007C088
)

// IDEREGS（ntdddisk.h）—— ATA 寄存器 8 字节
type ideRegs struct {
	bFeaturesReg     byte
	bSectorCountReg  byte
	bSectorNumberReg byte
	bCylLowReg       byte
	bCylHighReg      byte
	bDriveHeadReg    byte
	bCommandReg      byte
	bReserved        byte
}

// SENDCMDINPARAMS —— 输入；bBuffer 是变长占位（实际内联 512 字节用底下 byte slice 自补）
type sendCmdInParams struct {
	cBufferSize  uint32
	irDriveRegs  ideRegs
	bDriveNumber byte
	bReserved    [3]byte
	dwReserved   [4]uint32
	bBuffer      [1]byte
}

// SENDCMDOUTPARAMS —— 输出，含 driverStatus + 512 字节数据
type sendCmdOutParams struct {
	cBufferSize  uint32
	driverStatus [12]byte // ntdddisk.h DRIVERSTATUS, including two reserved ULONGs
	bBuffer      [512]byte
}

// STORAGE_PREDICT_FAILURE
type storagePredictFailure struct {
	PredictFailure uint32
	VendorSpecific [512]byte
}

// Query identity independently from health. Even if an ATA driver denies
// the access flags required for SMART_RCV_DRIVE_DATA, the property and
// device-number IOCTLs often remain accessible with metadata-only access.
func querySmartNative(ctx context.Context, path string) *SmartHealth {
	number, ok := parsePhysicalDriveNumber(path)
	if !ok {
		return &SmartHealth{Source: "volume-unresolved", Notes: "未能将该卷映射到唯一物理盘。请在设备列表中选择对应的物理硬盘。"}
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil
	}
	var handle windows.Handle
	var access uint32
	for _, access = range []uint32{windows.GENERIC_READ | windows.GENERIC_WRITE, windows.GENERIC_READ, 0} {
		if ctx.Err() != nil {
			return nil
		}
		handle, err = windows.CreateFile(name, access, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			break
		}
	}
	if err != nil {
		smartLogger.Warn("打开物理盘失败", "path", path, "err", err)
		return &SmartHealth{Source: "device-open-failed", Notes: "无法打开物理盘。请检查连接和磁盘访问权限，再刷新设备。"}
	}
	defer windows.CloseHandle(handle)
	desc := readDeviceDescriptor(handle)
	model, bus, _ := physicalDriveMetadata(desc)
	id := deviceIDFromHandle(handle, number)
	var h *SmartHealth
	if bus == "NVMe" || isNVMeDrive(handle) {
		h = querySmartNVMeWindows(handle)
		if h == nil {
			h = &SmartHealth{Source: "native-nvme-blocked", Notes: "已识别 NVMe 硬盘，驱动未返回 SMART。请检查管理员权限或使用支持该控制器的驱动。"}
		}
	} else {
		h = readWindowsPrediction(handle)
		if access&windows.GENERIC_WRITE != 0 && (bus == "ATA" || bus == "SATA" || bus == "SAS" || h != nil && bus == "") {
			if h == nil && (bus == "ATA" || bus == "SATA") {
				if data := readATAWindows(handle, number, true); data != nil {
					h = parseATASmartData(data)
					h.Source = "native"
				}
			}
			if h == nil {
				h = &SmartHealth{}
			}
			if data := readATAWindows(handle, number, false); data != nil {
				h.Model, h.Serial, h.Firmware = ataSwapStringWindows(data[54:94]), ataSwapStringWindows(data[20:40]), ataSwapStringWindows(data[46:54])
			}
		}
	}
	h = withStorageIdentity(h, desc)
	if h == nil {
		h = &SmartHealth{}
	}
	h.DeviceID = id
	if !ValidSerial(h.Serial) {
		h.Serial = ""
	}
	if h.Model == "" {
		h.Model = model
	}
	if !h.Available {
		switch {
		case access == 0:
			h.Source = "metadata-only"
			h.Notes = "Windows 仅允许读取设备信息。请以管理员身份重新打开软件，再尝试磁盘读测。"
		case bus == "USB" || bus == "SD" || bus == "MMC":
			h.Source = "external-storage"
			h.Notes = "设备或转接器没有返回 SMART。可尝试直连硬盘或更换支持 SMART 的转接器。"
		case h.Notes == "":
			h.Source = "storage-descriptor"
			h.Notes = "设备驱动未返回 SMART 健康数据。"
		}
	}
	return h
}

func deviceIDFromHandle(handle windows.Handle, number uint32) string {
	var guid [40]byte
	var n uint32
	const ioctlStorageGetDeviceNumberEx = 0x002D1084
	var id string
	if windows.DeviceIoControl(handle, ioctlStorageGetDeviceNumberEx, nil, 0, &guid[0], uint32(len(guid)), &n, nil) == nil && n == uint32(len(guid)) {
		id = storageDeviceID(guid[:], number)
	}
	return id
}

func readWindowsPrediction(handle windows.Handle) *SmartHealth {
	var pf storagePredictFailure
	var n uint32
	size := uint32(unsafe.Sizeof(pf))
	if windows.DeviceIoControl(handle, ioctlStoragePredictFailure, nil, 0, (*byte)(unsafe.Pointer(&pf)), size, &n, nil) != nil || n < 4 || n < size && pf.PredictFailure == 0 {
		return nil
	}
	h := predictedHealth(pf.VendorSpecific[:], pf.PredictFailure != 0)
	if !h.Available {
		return nil
	}
	h.Source = "native"
	return h
}

func readDeviceDescriptor(hFile windows.Handle) []byte {
	q := storagePropertyQuery{
		PropertyID: 0, // StorageDeviceProperty
		QueryType:  storageQueryStandard,
	}
	var buf [4096]byte
	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		hFile,
		ioctlStorageQueryProperty,
		(*byte)(unsafe.Pointer(&q)), uint32(unsafe.Sizeof(q)),
		&buf[0], uint32(len(buf)),
		&bytesReturned, nil,
	); err != nil {
		return nil
	}
	if bytesReturned > uint32(len(buf)) {
		return nil
	}
	return buf[:bytesReturned]
}

// SMART_RCV_DRIVE_DATA supports read-only IDENTIFY DEVICE and SMART READ DATA.
// The latter requires the ATA SMART signature in the cylinder registers.
func readATAWindows(handle windows.Handle, number uint32, smart bool) []byte {
	if number > 255 {
		return nil
	}
	in := sendCmdInParams{cBufferSize: 512, bDriveNumber: byte(number)}
	in.irDriveRegs = ideRegs{bSectorCountReg: 1, bDriveHeadReg: 0xA0 | byte(number&1)<<4, bCommandReg: 0xEC}
	if smart {
		in.irDriveRegs.bCommandReg = 0xB0
		in.irDriveRegs.bFeaturesReg = 0xD0
		in.irDriveRegs.bSectorNumberReg = 1
		in.irDriveRegs.bCylLowReg = 0x4F
		in.irDriveRegs.bCylHighReg = 0xC2
	}
	var out sendCmdOutParams
	var n uint32
	size := uint32(unsafe.Sizeof(out))
	if windows.DeviceIoControl(handle, smartRcvDriveData, (*byte)(unsafe.Pointer(&in)), uint32(unsafe.Offsetof(in.bBuffer)), (*byte)(unsafe.Pointer(&out)), size, &n, nil) != nil ||
		n < size || out.cBufferSize < 512 || out.driverStatus[0] != 0 {
		return nil
	}
	if smart {
		var sum byte
		for _, v := range out.bBuffer {
			sum += v
		}
		if sum != 0 {
			return nil
		}
	}
	return out.bBuffer[:]
}

// ataSwapStringWindows IDENTIFY DEVICE 字符串字段是 16 位字节交换 + 末尾空格 padding
func ataSwapStringWindows(b []byte) string {
	out := make([]byte, len(b))
	for i := 0; i+1 < len(b); i += 2 {
		out[i] = b[i+1]
		out[i+1] = b[i]
	}
	return strings.Trim(string(out), " \x00")
}

// tryParseDriveIndex 从 "disk0" / "physicaldrive0" / "0" 提取数字
func tryParseDriveIndex(s string) int {
	s = strings.ToLower(s)
	for _, prefix := range []string{`\\.\physicaldrive`, "physicaldrive", "disk"} {
		if strings.HasPrefix(s, prefix) {
			rest := s[len(prefix):]
			if n, err := strconv.Atoi(rest); err == nil {
				return n
			}
		}
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return -1
}
