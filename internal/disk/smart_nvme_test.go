package disk

import (
	"encoding/binary"
	"testing"
)

// TestParseNVMeSmartHealthLog_Healthy 构造一份"全绿"的 NVMe SMART Log，
// 验证解析后所有字段映射正确。
func TestParseNVMeSmartHealthLog_Healthy(t *testing.T) {
	log := make([]byte, 512)
	// Critical Warning = 0 (健康)
	log[0] = 0
	// Composite Temperature = 318K (45°C，典型 SSD 工作温度)
	binary.LittleEndian.PutUint16(log[1:3], 318)
	log[3] = 100 // Available Spare = 100%
	log[4] = 10  // Available Spare Threshold = 10%
	log[5] = 2   // Percentage Used = 2% (基本全新)
	// Power On Hours = 19467 hours (低 64 bit)
	binary.LittleEndian.PutUint64(log[128:136], 19467)
	// Media Errors = 0
	// Unsafe Shutdowns = 51 (低 64 bit)
	binary.LittleEndian.PutUint64(log[144:152], 51)

	h := parseNVMeSmartHealthLog(log)
	if h == nil {
		t.Fatal("parseNVMeSmartHealthLog 返回 nil")
	}
	if !h.Available {
		t.Error("Available 应为 true")
	}
	if !h.Healthy {
		t.Error("Healthy 应为 true (CW=0, PercentUsed<100, MediaErrors=0)")
	}
	if h.Temperature != 45 {
		t.Errorf("Temperature: 期望 45°C, 得到 %d", h.Temperature)
	}
	if h.PowerOnHours != 19467 {
		t.Errorf("PowerOnHours: 期望 19467, 得到 %d", h.PowerOnHours)
	}
	if h.UncorrectableErrors != 0 {
		t.Errorf("UncorrectableErrors: 期望 0, 得到 %d", h.UncorrectableErrors)
	}
	if h.UnsafeShutdowns != 51 || h.Reallocated != 0 || h.HasCriticalIssue() {
		t.Errorf("非正常关机不应计为坏扇区: %+v", h)
	}
}

// TestParseNVMeSmartHealthLog_CriticalWarning 任何 critical warning bit
// 都应该让 Healthy=false。
func TestParseNVMeSmartHealthLog_CriticalWarning(t *testing.T) {
	for _, bit := range []byte{0x01, 0x02, 0x04, 0x08, 0x10, 0x20} {
		log := make([]byte, 512)
		log[0] = bit
		log[3] = 100
		binary.LittleEndian.PutUint16(log[1:3], 318)
		h := parseNVMeSmartHealthLog(log)
		if h == nil || h.Healthy {
			t.Errorf("CriticalWarning bit 0x%02X 应让 Healthy=false, 得到 %+v", bit, h)
		}
	}
}

// TestParseNVMeSmartHealthLog_WornOutSSD 写满寿命（PercentageUsed >= 100）应不健康。
func TestParseNVMeSmartHealthLog_WornOutSSD(t *testing.T) {
	log := make([]byte, 512)
	log[0] = 0
	log[5] = 105 // 写超 100%
	h := parseNVMeSmartHealthLog(log)
	if h.Healthy {
		t.Error("PercentageUsed=105 应让 Healthy=false")
	}
}

// TestParseNVMeSmartHealthLog_LowSpare 备用空间低于阈值应不健康。
func TestParseNVMeSmartHealthLog_LowSpare(t *testing.T) {
	log := make([]byte, 512)
	log[3] = 5  // Available Spare = 5%
	log[4] = 10 // Threshold = 10%  → spare 已掉到阈值以下
	h := parseNVMeSmartHealthLog(log)
	if h.Healthy {
		t.Error("Available Spare(5%) < Threshold(10%) 应让 Healthy=false")
	}
}

// TestParseNVMeSmartHealthLog_MediaErrors media errors > 0 应不健康。
func TestParseNVMeSmartHealthLog_MediaErrors(t *testing.T) {
	log := make([]byte, 512)
	binary.LittleEndian.PutUint64(log[160:168], 7)
	h := parseNVMeSmartHealthLog(log)
	if h.Healthy {
		t.Error("MediaErrors=7 应让 Healthy=false")
	}
	if h.UncorrectableErrors != 7 {
		t.Errorf("UncorrectableErrors: 期望 7, 得到 %d", h.UncorrectableErrors)
	}
}

// TestParseNVMeSmartHealthLog_TruncatedLog 不到 192 字节应返回 nil。
func TestParseNVMeSmartHealthLog_TruncatedLog(t *testing.T) {
	short := make([]byte, 100)
	if h := parseNVMeSmartHealthLog(short); h != nil {
		t.Errorf("100B log 应返回 nil, 得到 %+v", h)
	}
}

func TestNVMeReadCommandAndEmptyData(t *testing.T) {
	c := linuxHealthCommand()
	if binary.Size(c) != 72 || c.DataBytes != 512 || c.Opcode != 2 || c.CDW10 != 0x7f0002 || c.NSID != 0xffffffff || c.TimeoutMS == 0 {
		t.Fatalf("%+v", c)
	}
	if parseNVMeSmartHealthLog(make([]byte, 512)) != nil {
		t.Fatal("empty bridge response should be unknown")
	}
}

func TestWindowsNVMeResponseStatusAndBounds(t *testing.T) {
	b := windowsNVMeQuery()
	put := binary.LittleEndian.PutUint32
	if len(b) != 560 || b[0] != 50 || b[16] != 2 || b[24] != 40 {
		t.Fatal("health property layout")
	}
	put(b, 48)
	put(b[4:], 48)
	b[48+3] = 100
	if h := windowsNVMeResult(b, 560, true); h == nil || h.HasCriticalIssue() {
		t.Fatal(h)
	}
	if windowsNVMeResult(b, 559, true) != nil {
		t.Fatal("short descriptor accepted")
	}
	put(b[24:], 0xfffffff0)
	if windowsNVMeResult(b, 560, true) != nil {
		t.Fatal("invalid log offset accepted")
	}
	b = make([]byte, 656)
	put(b[52:], 144)
	put(b[36:], 512)
	b[144] = 1
	if windowsNVMeResult(b, 656, false) != nil {
		t.Fatal("pending command accepted")
	}
	put(b[16:], 1)
	if h := windowsNVMeResult(b, 656, false); h == nil || !h.HasCriticalIssue() {
		t.Fatal("missed health warning")
	}
	if windowsNVMeResult(b, 655, false) != nil {
		t.Fatal("short pass-through accepted")
	}
}
