package netfs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// SMBConfig SMB 连接参数
type SMBConfig struct {
	Host     string // "server.local" 或 "192.168.1.100"
	Port     int    // 默认 445
	User     string
	Password string
	Domain   string // 可选，默认 WORKGROUP
	Share    string // 例 "data"
}

// SMBFileReader 打开远程 SMB 共享里的镜像文件，实现 disk.DiskReader 接口。
//
// 调用：
//
//	r, err := OpenSMB(ctx, SMBConfig{...}, "path/to/image.img")
//	defer r.Close()
//
// 之后可直接喂给 engine.ScanWithReader。
type SMBFileReader struct {
	session   *SMBSession
	handle    *smbFileHandle
	path      string
	closeOnce sync.Once
	closeErr  error
}

// OpenSMB uses the same connection and share lifecycle as an SMB scan.
func OpenSMB(ctx context.Context, cfg SMBConfig, filePath string) (*SMBFileReader, error) {
	session, err := DialSMB(ctx, SMBScanConfig{Host: cfg.Host, Port: cfg.Port, User: cfg.User, Password: cfg.Password, Domain: cfg.Domain})
	if err != nil {
		return nil, err
	}
	handle, err := session.OpenFileReader(ctx, cfg.Share, filePath)
	if err != nil {
		return nil, errors.Join(err, session.Close())
	}
	return &SMBFileReader{
		session: session, handle: handle,
		path: fmt.Sprintf("smb://%s/%s/%s", cfg.Host, cfg.Share, strings.ReplaceAll(filePath, "/", `\`)),
	}, nil
}

func (r *SMBFileReader) Open() error { return nil }
func (r *SMBFileReader) Close() error {
	r.closeOnce.Do(func() {
		r.closeErr = errors.Join(r.handle.Close(), r.session.Close())
	})
	return r.closeErr
}
func (r *SMBFileReader) Size() (int64, error)                    { return r.handle.Size(), nil }
func (r *SMBFileReader) SectorSize() int                         { return 512 }
func (r *SMBFileReader) DevicePath() string                      { return r.path }
func (r *SMBFileReader) ReadAt(p []byte, off int64) (int, error) { return r.handle.ReadAt(p, off) }
