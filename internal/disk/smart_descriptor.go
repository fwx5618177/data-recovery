package disk

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"strings"
)

// Offsets refer to the start of STORAGE_DEVICE_DESCRIPTOR (ntddstor.h).
// Keep this parser portable so Windows packet fixtures also run in Unix CI.
func storageIdentity(buf []byte) (string, string) {
	if len(buf) < 36 {
		return "", ""
	}
	read := func(field int) string {
		offset := binary.LittleEndian.Uint32(buf[field : field+4])
		if offset < 36 || uint64(offset) >= uint64(len(buf)) {
			return ""
		}
		part := buf[offset:]
		end := bytes.IndexByte(part, 0)
		if end < 0 {
			return ""
		}
		return strings.TrimSpace(string(part[:end]))
	}
	return read(16), read(24)
}

// STORAGE_PROPERTY_QUERY with STORAGE_PROTOCOL_SPECIFIC_DATA at byte 8.
// Ask the Windows storage stack for the NVMe health log rather than relying
// on vendor-specific pass-through access. Both buffers are 512-byte log reads.
func windowsNVMeQuery() []byte {
	b := make([]byte, 8+40+512)
	le := binary.LittleEndian
	le.PutUint32(b, 50)     // StorageDeviceProtocolSpecificProperty
	le.PutUint32(b[8:], 3)  // ProtocolTypeNvme
	le.PutUint32(b[12:], 2) // NVMeDataTypeLogPage
	le.PutUint32(b[16:], 2) // NVME_LOG_PAGE_HEALTH_INFO
	le.PutUint32(b[24:], 40)
	le.PutUint32(b[28:], 512)
	return b
}

func windowsNVMeResult(b []byte, returned uint32, property bool) *SmartHealth {
	if uint64(returned) > uint64(len(b)) || returned < 56 {
		return nil
	}
	le := binary.LittleEndian
	var off, size uint64
	if property {
		if le.Uint32(b) != 48 || le.Uint32(b[4:]) != 48 || le.Uint32(b[8:]) != 3 || le.Uint32(b[12:]) != 2 {
			return nil
		}
		off = 8 + uint64(le.Uint32(b[24:]))
		size = uint64(le.Uint32(b[28:]))
		if off < 48 {
			return nil
		}
	} else {
		// STORAGE_PROTOCOL_STATUS_PENDING is zero, SUCCESS is one.
		if le.Uint32(b[16:]) != 1 {
			return nil
		}
		off = uint64(le.Uint32(b[52:]))
		size = uint64(le.Uint32(b[36:]))
		if off < 144 {
			return nil
		}
	}
	if size < 512 || off+size > uint64(returned) {
		return nil
	}
	h := parseNVMeSmartHealthLog(b[off : off+512])
	if h != nil {
		h.Source = "native-nvme"
	}
	return h
}

// A direct-attached disk can expose its identity even if SMART is blocked.
// A bridge, RAID controller or removable reader may identify the enclosure.
func withStorageIdentity(h *SmartHealth, desc []byte) *SmartHealth {
	model, bus, removable := physicalDriveMetadata(desc)
	_, serial := storageIdentity(desc)
	if removable || (bus != "ATA" && bus != "SATA" && bus != "NVMe" && bus != "SAS") || !ValidSerial(serial) {
		return h
	}
	if h == nil {
		h = &SmartHealth{Source: "storage-descriptor", Notes: "已读取设备序列号，未获取 SMART 健康数据。"}
	}
	if h.Source == "identity-conflict" || ValidSerial(h.Serial) {
		return h
	}
	h.Serial = serial
	if h.Model == "" {
		h.Model = model
	}
	return h
}

// Device IDs are opaque Windows hardware GUIDs, never drive numbers,
// volume serials, or substitutes for a manufacturer serial in a grade.
func ValidDeviceID(id string) bool {
	if len(id) != 32 || strings.Trim(id, "0") == "" || strings.Trim(id, "f") == "" || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// STORAGE_DEVICE_NUMBER_EX (ntddstor.h). Reject random IDs (missing or
// conflicting hardware IDs), unknown flags, and replies for another disk.
func storageDeviceID(b []byte, number uint32) string {
	le := binary.LittleEndian
	if len(b) < 40 || le.Uint32(b) != 40 || le.Uint32(b[4:]) != 40 ||
		le.Uint32(b[8:])&^4 != 0 || le.Uint32(b[12:]) != 7 ||
		number == ^uint32(0) || le.Uint32(b[16:]) != number {
		return ""
	}
	id := hex.EncodeToString(b[20:36])
	if !ValidDeviceID(id) {
		return ""
	}
	return id
}
