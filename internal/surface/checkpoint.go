package surface

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"time"

	"data-recovery/internal/disk"
)

func (o Options) planned(size int64) int64 {
	if o.LimitBytes > 0 {
		size = min(size, o.LimitBytes)
	}
	if o.Mode == "quick" {
		size = min(size, 1<<30)
	}
	return size
}

// Permute the complete blocks without storing an offset table. Each step is
// invertible on 2^k values. Cycle walking restricts the permutation to [0,n).
// Keep a short tail at the end so progress can resume by byte count alone.
func randomIndex(i, n int64) int64 {
	if n < 2 || i >= n {
		return i
	}
	k := bits.Len64(uint64(n - 1))
	mask := uint64(1)<<k - 1
	v := uint64(i)
	for {
		v = (v*0xd6e8feb86659fd93 + 0xa0761d6478bd642f) & mask
		v ^= v >> ((k + 1) / 2)
		v = (v*0x94d049bb133111eb + 0x9e3779b97f4a7c15) & mask
		v ^= v >> ((k + 2) / 3)
		if v < uint64(n) {
			return int64(v)
		}
	}
}

func (r *Result) checkHealth(h *disk.SmartHealth) error {
	if !r.IsDevice {
		return nil
	}
	if h == nil || h.Source == "identity-conflict" {
		return errors.New("无法核对设备身份")
	}
	if id := r.Options.DeviceID; id != "" && h.DeviceID != id {
		return errors.New("硬盘标识丢失或已更换，请刷新设备并重新选择")
	}
	r.PeakTemp = max(r.PeakTemp, h.Temperature)
	if h.HasCriticalIssue() {
		return errors.New("SMART 报告风险，已停止读测")
	}
	if h.Temperature >= 60 {
		return errors.New("达到读测温度保护阈值 60°C")
	}
	if r.Before != nil && r.Before.Serial != "" && h.Serial != r.Before.Serial {
		return errors.New("设备序列号变化或丢失")
	}
	if !h.Available && (r.Options.RequireSmart || r.Before != nil && r.Before.Available) {
		return errors.New("无法获取所需的 SMART 数据")
	}
	return nil
}

func imageID(r *Result, d disk.DiskReader) (string, error) {
	info, err := os.Stat(r.Source)
	if err != nil || !info.Mode().IsRegular() || info.Size() != r.Size {
		return "", errors.New("无法核实镜像元信息")
	}
	hash := sha256.New()
	fmt.Fprintf(hash, "image-v1/%d/%d/", info.Size(), info.ModTime().UnixNano())
	buf := make([]byte, min(4096, r.Planned))
	last := r.Planned - int64(len(buf))
	reader := disk.NewTimeoutReader(d, r.Options.Timeout)
	for _, off := range []int64{0, last / 2, last} {
		n, err := reader.ReadAt(buf, off)
		if n != len(buf) || err != nil {
			return "", errors.New("镜像采样失败")
		}
		hash.Write(buf)
		if last == 0 {
			break
		}
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func (r *Result) verifyImage(h Hooks) error {
	d := r.reader(h)
	if err := disk.OpenWithTimeout(d, r.Options.Timeout); err != nil {
		return err
	}
	defer d.Close()
	fingerprint, err := imageID(r, d)
	if err != nil || fingerprint != r.Fingerprint {
		return errors.New("检测期间镜像发生变化或已移除")
	}
	return nil
}

func readSnapshot(path string) (*Result, error) {
	if disk.IsDevicePath(path) {
		return nil, errors.New("仅接受 JSON 文件")
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return nil, errors.New("输入必须为不大于 1 MiB 的普通结果文件")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return nil, errors.New("无效的结果文件")
	}
	var r Result
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// Load never opens the source path contained in an offline report.
func Load(path string) (*Result, error) {
	r, err := readSnapshot(path)
	if err != nil {
		return nil, err
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	r.Grade = r.Assess()
	return r, nil
}

func (r *Result) matchesDeviceFingerprint() bool {
	if r.Before == nil || r.Options.DeviceID != "" && r.Options.DeviceID != r.Before.DeviceID {
		return false
	}
	if expected := r.Options.ExpectedFingerprint(); expected != "" {
		return r.Fingerprint == expected && (r.Options.Serial == "" || r.Before.Serial == r.Options.Serial)
	}
	return disk.ValidSerial(r.Before.Serial) && r.Before.Serial == r.Fingerprint
}

func (r *Result) prepare(d disk.DiskReader) error {
	if !r.IsDevice {
		id, err := imageID(r, d)
		if err != nil {
			return err
		}
		if r.Fingerprint != "" && r.Fingerprint != id {
			return errors.New("轮次之间镜像发生变化")
		}
		r.Fingerprint = id
	} else if r.Options.DeviceID != "" && r.Options.Serial == "" {
		r.Fingerprint = r.Options.ExpectedFingerprint()
	} else if r.Before != nil && disk.ValidSerial(r.Before.Serial) {
		r.Fingerprint = r.Before.Serial
	}
	if r.Options.ResumeFrom == "" {
		return nil
	}
	prev, err := readCheckpoint(r.Options.ResumeFrom)
	if err != nil {
		return err
	}
	old, newOpt := prev.Options, r.Options
	old.ResumeFrom, newOpt.ResumeFrom = "", ""
	if old != newOpt || prev.Source != r.Source || r.Fingerprint == "" || r.Fingerprint != prev.Fingerprint ||
		prev.Size != 0 && (prev.Size != r.Size || prev.Sector != r.Sector) ||
		prev.Blocks > 0 && len(prev.Map) == 0 ||
		r.IsDevice && prev.Size != 0 && (!prev.matchesDeviceFingerprint()) {
		return errors.New("断点来源、指纹或检测配置不一致")
	}
	// A completed intermediate round is durable even if shutdown occurs before
	// the first progress record of the next round was published.
	if prev.Status == "complete" || prev.Status == "partial" {
		if prev.Pass+1 != r.Pass {
			return errors.New("断点轮次不一致")
		}
		r.History = append(prev.History, prev.Round())
		return nil
	}
	if prev.Pass != r.Pass {
		return errors.New("断点轮次不一致")
	}
	if prev.Size == 0 {
		r.History = prev.History
		return nil
	}
	prev.ID, prev.Options = r.ID, r.Options
	prev.Status, prev.Error, prev.Finished, prev.Grade = "running", "", time.Time{}, nil
	prev.After, prev.Latest = nil, r.Before
	prev.PeakTemp = max(prev.PeakTemp, r.PeakTemp)
	*r = *prev
	return nil
}

func (r *Result) mapBlock(a Anomaly) {
	n := 1 + (r.Planned-1)/r.Options.BlockBytes
	if len(r.Map) == 0 {
		r.Map = make([]int, min(512, n))
		for i := range r.Map {
			r.Map[i] = -1
		}
	}
	i := a.Offset / r.Options.BlockBytes * int64(len(r.Map)) / n
	severity := bin(a.Latency)
	if a.Error != "" {
		severity = 5
	}
	r.Map[i] = max(r.Map[i], severity)
	if severity >= 4 && len(r.Alerts) < 64 {
		r.Alerts = append(r.Alerts, a)
	}
}

func LoadCheckpoint(path string) (*Result, error) {
	lock, err := ClaimDirectory(filepath.Dir(path), false)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	return readCheckpoint(path)
}

func readCheckpoint(path string) (*Result, error) {
	prev, err := readSnapshot(path)
	if err != nil {
		return nil, err
	}
	if prev.Status == "running" {
		if err := prev.VerifyInterruptedLog(path); err != nil {
			return nil, err
		}
		prev.Finished = time.Now()
		prev.Status, prev.Error = "cancelled", "interrupted"
	}
	if prev.Validate() != nil || prev.Pass < 1 || prev.Fingerprint == "" || prev.Errors >= prev.Options.MaxErrors || prev.Risk() || prev.PeakTemp >= 60 || len(prev.History) != prev.Pass-1 {
		return nil, errors.New("断点无效或存在无法继续的风险")
	}
	if prev.Status == "complete" || prev.Status == "partial" {
		if prev.Pass < prev.Options.Passes && prev.Errors == 0 {
			return prev, nil
		}
		return nil, errors.New("全部轮次已完成")
	}
	for _, retry := range prev.Retests {
		if retry.Error != "" {
			return nil, errors.New("上次复测读错，无法自动续扫")
		}
	}
	if prev.Status != "cancelled" || prev.Size == 0 && prev.Pass == 1 {
		return nil, errors.New("断点无效，已读完，或存在无法继续的风险")
	}

	return prev, nil
}
