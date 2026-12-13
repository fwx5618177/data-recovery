package ios

// ============================================================================
// iOS 备份扫描的"会话"总控：把 bplist + keybag + Manifest.db + 文件解密串起来。
//
// 生命周期：
//   DialBackup → (可能 Unlock) → EnumerateFiles → 对每个文件 Recover → Close
//
// 设计目的：Engine 层只需要和这个 Session 打交道，不用管加密/未加密两条路径。
// ============================================================================

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"data-recovery/internal/safefile"
)

// Session 一次 iOS 备份扫描的完整上下文。
type Session struct {
	Backup *Backup

	// 未加密备份里 this == nil；加密解锁成功后非 nil
	classKeys map[uint32][]byte

	// 已打开的 Manifest.db 连接
	db          *sql.DB
	manifestTmp string // 加密路径下，临时明文 db 的位置（Close 时删）
}

// DialBackup 打开一份备份，准备做文件枚举。
//
//   - 未加密备份：直接打开 Manifest.db
//   - 加密备份：
//     password == ""  → 返回 ErrEncrypted，UI 应要用户输密码后再调一次
//     password 正确   → 解 keybag + 解 Manifest.db 到临时文件 + 打开
//     password 错误   → 返回带"密码错误"字样的 err
func DialBackup(ctx context.Context, backup *Backup, password string) (*Session, error) {
	if backup == nil {
		return nil, fmt.Errorf("backup 为 nil")
	}
	if !backup.IsEncrypted {
		db, err := OpenManifestDB(backup.ManifestDBPath)
		if err != nil {
			return nil, err
		}
		return &Session{Backup: backup, db: db}, nil
	}

	// 加密路径
	if password == "" {
		return nil, ErrEncrypted
	}

	manifest, err := backup.ReadManifestPlist()
	if err != nil {
		return nil, fmt.Errorf("读 Manifest.plist 失败: %w", err)
	}
	bkbBlob := manifest.GetData("BackupKeyBag")
	if len(bkbBlob) == 0 {
		return nil, fmt.Errorf("manifest.plist 里没有 BackupKeyBag（不像是加密备份？）")
	}
	kb, err := ParseKeybag(bkbBlob)
	if err != nil {
		return nil, fmt.Errorf("解析 BackupKeyBag 失败: %w", err)
	}
	classKeys, err := kb.Unlock(password)
	if err != nil {
		return nil, fmt.Errorf("解锁备份失败（密码错？）：%w", err)
	}

	// ManifestKey 字段用来解 Manifest.db 本身
	mkBlob := manifest.GetData("ManifestKey")
	if len(mkBlob) == 0 {
		return nil, fmt.Errorf("manifest.plist 里没有 ManifestKey")
	}
	mk, err := DecryptManifestKey(mkBlob, classKeys)
	if err != nil {
		return nil, err
	}

	// 解到临时文件（.tmp，Close 时删除）
	tmp, err := os.CreateTemp("", "manifest-*.db")
	if err != nil {
		return nil, fmt.Errorf("创建临时明文 Manifest.db 失败: %w", err)
	}
	tmp.Close()
	if err := DecryptManifestDBFile(backup.ManifestDBPath, tmp.Name(), mk.Key); err != nil {
		os.Remove(tmp.Name())
		return nil, err
	}

	db, err := OpenManifestDB(tmp.Name())
	if err != nil {
		os.Remove(tmp.Name())
		return nil, err
	}

	return &Session{
		Backup:      backup,
		classKeys:   classKeys,
		db:          db,
		manifestTmp: tmp.Name(),
	}, nil
}

// Close 关闭数据库连接，删除解密出的临时文件。
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.db != nil {
		if err := s.db.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.db = nil
	}
	if s.manifestTmp != "" {
		if err := os.Remove(s.manifestTmp); err != nil && firstErr == nil && !os.IsNotExist(err) {
			firstErr = err
		}
		s.manifestTmp = ""
	}
	// class keys 里是敏感内存，用完清零（best effort；Go 不保证）
	for k, v := range s.classKeys {
		for i := range v {
			v[i] = 0
		}
		delete(s.classKeys, k)
	}
	return firstErr
}

// IsEncrypted 当前会话是否解锁的是加密备份。
func (s *Session) IsEncrypted() bool { return s != nil && s.classKeys != nil }

// EnumerateFiles 遍历 Manifest.db，把每条 file record 回调到 onRecord。
// Pin the identity of the individual payload, not just the database.
func (s *Session) EnumerateFiles(ctx context.Context, onRecord func(FileRecord)) error {
	return EnumerateFiles(ctx, s.db, func(rec FileRecord) {
		if rec.IsFile() {
			path, err := s.sourcePath(rec)
			if err == nil {
				rec.source, err = os.Lstat(path)
			}
			rec.unavailable = err != nil || !rec.source.Mode().IsRegular() || s.IsEncrypted() && len(rec.EncryptionKey) != 44
			if !rec.unavailable && !s.IsEncrypted() {
				if rec.Size == 0 {
					rec.Size = rec.source.Size()
				}
				rec.unavailable = rec.Size != rec.source.Size()
			}
		}
		onRecord(rec)
	})
}

func (r FileRecord) Unavailable() bool { return r.unavailable }

func (s *Session) sourcePath(rec FileRecord) (string, error) {
	if len(rec.FileID) < 2 || !filepath.IsLocal(rec.FileID) || strings.ContainsAny(rec.FileID, "/\\:") || strings.HasPrefix(rec.FileID, "..") {
		return "", fmt.Errorf("备份 FileID 无效")
	}
	folder := filepath.Join(s.Backup.Root, rec.FileID[:2])
	if st, err := os.Lstat(folder); err != nil || !st.IsDir() {
		return "", fmt.Errorf("备份文件目录无效")
	}
	return filepath.Join(folder, rec.FileID), nil
}

// RecoverFile exports to a new file and removes incomplete output on failure.
func (s *Session) RecoverFile(rec FileRecord, outputPath string) error {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}
	out, err := os.OpenFile(outputPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = s.WriteFile(rec, out)
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(outputPath)
	}
	return err
}

// WriteFile streams a manifest entry into a bounded preview or a verified output.
func (s *Session) WriteFile(rec FileRecord, dst io.Writer) error {
	if !rec.IsFile() {
		return fmt.Errorf("不是普通文件（flags=%d）", rec.Flags)
	}
	if rec.unavailable {
		return fmt.Errorf("缺少可用备份原件或文件加密信息")
	}
	path, err := s.sourcePath(rec)
	if err != nil {
		return err
	}
	src, err := safefile.OpenNoFollow(path)
	if err != nil {
		return err
	}
	defer src.Close()
	check := func() error {
		st, err := src.Stat()
		if err != nil || !st.Mode().IsRegular() || rec.source != nil && (!os.SameFile(rec.source, st) || rec.source.Size() != st.Size() || !rec.source.ModTime().Equal(st.ModTime())) {
			return fmt.Errorf("iOS 备份文件已变化，请重新扫描")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	if s.IsEncrypted() || s.Backup.IsEncrypted {
		// Missing/unrecognized encrypted metadata must never turn a raw
		// encrypted payload into a "successful" recovered plaintext file.
		if len(rec.EncryptionKey) == 0 {
			return fmt.Errorf("加密备份缺少可用的文件加密信息")
		}
		_, err = decryptBackupTo(src, dst, rec, s.classKeys)
	} else {
		_, err = io.Copy(dst, src)
	}
	if changed := check(); changed != nil {
		return changed
	}
	return err
}
