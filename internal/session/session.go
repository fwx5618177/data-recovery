// Package session 保存单次扫描。session.json 只记录进度和文件代号。
// 先写入文件基线，再原子切换元数据指针，最后删除旧基线和旧日志。
package session

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"data-recovery/internal/types"
)

const appDirName = "DataRecoveryMaster"

const (
	snapshotFile  = "session.json"
	appendLogFile = "session.log.jsonl"
)

// Snapshot 存盘结构。字段尽量扁平以便 JSON 往返。
type Snapshot struct {
	SourceFingerprint        string                 `json:"sourceFingerprint,omitempty"`
	IncludeDeletedPartitions bool                   `json:"includeDeletedPartitions,omitempty"`
	Version                  int                    `json:"version"`
	SavedAt                  time.Time              `json:"savedAt"`
	DrivePath                string                 `json:"drivePath"`
	DriveLabel               string                 `json:"driveLabel"`
	Mode                     string                 `json:"mode"`
	Progress                 types.ScanProgress     `json:"progress"`
	Files                    []*types.RecoveredFile `json:"files"`
	OutputDir                string                 `json:"outputDir,omitempty"`
	Completed                bool                   `json:"completed"`

	// CarverResumeOffset 深度扫描断点续扫锚点（字节位移，绝对磁盘地址）。
	// persistLoop 周期写入当前 carver 扫描点；用户在 WelcomePage 点"从断点
	// 继续"时，engine.Scan 从这个 offset 开始而不是 0。
	CarverResumeOffset int64 `json:"carverResumeOffset,omitempty"`
}

const currentVersion = 3

type metadata struct {
	Snapshot
	Generation  string `json:"generation"`
	HasBaseline bool   `json:"hasBaseline,omitempty"`
	LogBytes    int64  `json:"logBytes,omitempty"`
}

// Store 是带互斥锁的会话仓库，主程序持有一份。
type Store struct {
	mu           sync.Mutex
	dir          string
	snapshotPath string
	logPath      string
}

// NewStore 基于用户配置目录创建 store。
func NewStore() (*Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return nil, fmt.Errorf("无法定位用户配置目录: %w", err)
	}
	return NewStoreInDir(filepath.Join(base, appDirName))
}

func NewStoreInDir(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("创建会话目录失败 %s: %w", dir, err)
	}
	s := &Store{dir: dir, snapshotPath: filepath.Join(dir, snapshotFile), logPath: filepath.Join(dir, appendLogFile)}
	if _, err := s.readMetadata(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Path() string { return s.snapshotPath }

func (s *Store) LogPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logPath
}

func (s *Store) baseline(id string) string { return filepath.Join(s.dir, "session."+id+".files.json") }
func (s *Store) log(id string) string      { return filepath.Join(s.dir, "session."+id+".log.jsonl") }

// readMetadata 在 s.mu 下调用，启动时也用于找到之前的日志。
func (s *Store) readMetadata() (*metadata, error) {
	data, err := os.ReadFile(s.snapshotPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取会话失败: %w", err)
	}
	var m metadata
	if err := json.Unmarshal(data, &m); err != nil || m.Version < 1 || m.Version > currentVersion {
		return nil, nil
	}
	if m.Version < 3 {
		m.Generation = ""
		m.HasBaseline = false
		s.logPath = filepath.Join(s.dir, appendLogFile)
	} else {
		if m.Generation == "" || strings.Trim(m.Generation, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
			return nil, fmt.Errorf("无效会话标识")
		}
		s.logPath = s.log(m.Generation)
	}
	return &m, nil
}

// Save 在 Files 为 nil 时仅更新进度。非 nil（包括空切片）表示完整替换，
// 即使新旧扫描的盘符相同，也不能把旧日志混入新会话。
func (s *Store) Save(snap Snapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prev, err := s.readMetadata()
	if err != nil {
		return err
	}
	snap.Version = currentVersion
	if snap.SavedAt.IsZero() {
		snap.SavedAt = time.Now()
	}
	if snap.Files == nil && prev != nil && prev.DrivePath == snap.DrivePath && prev.Mode == snap.Mode &&
		prev.SourceFingerprint == snap.SourceFingerprint && prev.IncludeDeletedPartitions == snap.IncludeDeletedPartitions {
		if prev.Generation != "" {
			// 文件先落盘，再提交其对应的续扫偏移。
			n, err := syncLog(s.logPath)
			if err != nil {
				return err
			}
			if n < prev.LogBytes {
				return fmt.Errorf("扫描日志已截断，不能继续推进断点")
			}
			prev.LogBytes = n
			prev.Snapshot = snap
			return s.writeJSON(s.snapshotPath, prev)
		}
		full, err := s.readFiles(prev)
		if err != nil {
			return err
		}
		snap.Files = full.Files
	}
	return s.publish(prev, snap, false)
}

func syncLog(path string) (int64, error) {
	f, err := os.OpenFile(path, os.O_WRONLY, 0600)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func (s *Store) writeJSON(path string, v any) error {
	f, err := os.CreateTemp(s.dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetEscapeHTML(false)
	if err = enc.Encode(v); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s *Store) publish(prev *metadata, snap Snapshot, emptyLog bool) error {
	m := metadata{Snapshot: snap, Generation: rand.Text(), HasBaseline: len(snap.Files) > 0}
	m.Version = currentVersion
	m.Files = nil
	base, log := s.baseline(m.Generation), s.log(m.Generation)
	if m.HasBaseline {
		if err := s.writeJSON(base, snap.Files); err != nil {
			return err
		}
	}
	if emptyLog {
		if err := os.WriteFile(log, nil, 0600); err != nil {
			_ = os.Remove(base)
			return err
		}
	}
	if err := s.writeJSON(s.snapshotPath, m); err != nil {
		_ = os.Remove(base)
		_ = os.Remove(log)
		return err
	}
	if prev != nil && prev.HasBaseline {
		_ = os.Remove(s.baseline(prev.Generation))
	}
	_ = os.Remove(s.logPath)
	s.logPath = log
	return nil
}

// AppendFiles 串行追加一批新文件，每条记录一行 JSON。
//
// 多次调用是 O(k) k=本批文件数，与历史累积无关。崩溃时最后一行可能截断,
// Load 会跳过不完整记录并重置偏移，避免错误跳过缺失区间。
//
// nil / 空 slice 不开文件 (no-op)。
func (s *Store) AppendFiles(files []*types.RecoveredFile) error {
	if len(files) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	f, err := os.OpenFile(s.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("打开 append log 失败: %w", err)
	}
	w := bufio.NewWriter(f)
	enc := json.NewEncoder(w)
	for _, file := range files {
		if file == nil {
			continue
		}
		if err := enc.Encode(file); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// Compact 合并增量日志。只有新一代元数据发布成功后才移除旧日志。
func (s *Store) Compact() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMetadata()
	if err != nil || m == nil {
		return err
	}
	fi, err := os.Stat(s.logPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || fi.Size() == 0 {
		return err
	}
	full, err := s.readFiles(m)
	if err != nil {
		return err
	}
	return s.publish(m, *full, true)
}

func (s *Store) Load() (*Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMetadata()
	if err != nil || m == nil {
		return nil, err
	}
	return s.readFiles(m)
}

func (s *Store) readFiles(m *metadata) (*Snapshot, error) {
	snap := m.Snapshot
	if m.HasBaseline {
		f, err := os.Open(s.baseline(m.Generation))
		if err != nil {
			return nil, err
		}
		err = json.NewDecoder(f).Decode(&snap.Files)
		_ = f.Close()
		if err != nil {
			return nil, fmt.Errorf("读取扫描文件基线失败: %w", err)
		}
	}
	f, err := os.Open(s.logPath)
	if os.IsNotExist(err) {
		if m.LogBytes > 0 {
			snap.CarverResumeOffset = 0
			snap.Completed = false
		}
		return &snap, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < m.LogBytes {
		snap.CarverResumeOffset = 0
		snap.Completed = false
	}
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var file types.RecoveredFile
		if err := json.Unmarshal(scanner.Bytes(), &file); err != nil {
			// 不能确定损坏行的来源，保留其余记录但禁止跳过可能缺失的区间。
			snap.CarverResumeOffset = 0
			snap.Completed = false
			continue
		}
		snap.Files = append(snap.Files, &file)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return &snap, nil
}

func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, err := s.readMetadata()
	if err != nil {
		return err
	}
	paths := []string{s.snapshotPath, s.logPath}
	if m != nil && m.HasBaseline {
		paths = append(paths, s.baseline(m.Generation))
	}
	for _, p := range paths {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	s.logPath = filepath.Join(s.dir, appendLogFile)
	return nil
}
