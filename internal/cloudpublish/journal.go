package cloudpublish

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
	"golang.org/x/crypto/argon2"
)

var (
	errState      = errors.New("请指定独立的已存在本地 --state 目录，核对分片、进度和目录身份，勿覆盖已有记录")
	errJournal    = errors.New("本地分段记录无效或已变化，停止操作。请核对原审批、进度目录与口令")
	errLock       = errors.New("进度目录正在使用或无法锁定")
	errUnrecorded = errors.New("未能确认或保存 S3 上传编号，请先在控制台核对本次对象的未完成上传及费用")
	validUploadID = regexp.MustCompile(`^[a-zA-Z0-9._~+/-]{1,1000}={0,2}$`)
)

// The operator chooses an existing local directory. Its digest is stable
// while entries are added, but a replacement cannot inherit approval.
func stateBinding(dir string) (string, error) {
	id, err := storageplan.DirectoryIdentity(dir)
	if err != nil {
		return "", errState
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", errState
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte("s3-state/v1\x00"+abs+"\x00"+id))), nil
}

// Only a sealed, per-object upload ID is persisted. The local password
// authenticates the resume and abort capability independently of AWS keys.
type uploadJournal struct {
	root                   *os.Root
	lock                   *os.File
	dir, binding, approval string
	aead                   cipher.AEAD
}

func openJournal(dir string, report *Report, password []byte, exclusive bool) (*uploadJournal, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errState
	}
	j := &uploadJournal{root: root, dir: dir, binding: report.StateBinding, approval: report.Approval}
	if !j.valid() {
		j.close()
		return nil, errState
	}
	if exclusive {
		const name = ".dr-s3.lock"
		f, e := root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if os.IsExist(e) {
			f, e = safefile.OpenNoFollow(filepath.Join(dir, name))
		}
		if e != nil {
			j.close()
			return nil, errLock
		}
		j.lock = f
		fi, e := f.Stat()
		current, e2 := root.Lstat(name)
		if e != nil || e2 != nil || !fi.Mode().IsRegular() || !os.SameFile(fi, current) || lockJournal(f) != nil {
			j.close()
			return nil, errLock
		}
	}
	salt := sha256.Sum256([]byte("s3-resume/v1\x00" + j.approval))
	key := argon2.IDKey(password, salt[:], 3, 64*1024, 2, 32)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		j.close()
		return nil, errJournal
	}
	j.aead, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		j.close()
		return nil, errJournal
	}
	return j, nil
}

func (j *uploadJournal) close() {
	if j.lock != nil {
		_ = j.lock.Close()
	}
	_ = j.root.Close()
	j.aead = nil
}

func (j *uploadJournal) valid() bool {
	seal, err := stateBinding(j.dir)
	if err != nil || seal != j.binding {
		return false
	}
	a, e := j.root.Stat(".")
	b, e2 := os.Lstat(j.dir)
	return e == nil && e2 == nil && os.SameFile(a, b)
}

func (j *uploadJournal) record(number int) (string, []byte) {
	name := fmt.Sprintf("s3-part-%d.upload", number)
	return name, []byte(j.approval + "/" + name)
}

func (j *uploadJournal) load(number int) (string, error) {
	if !j.valid() {
		return "", errState
	}
	name, aad := j.record(number)
	if _, err := j.root.Lstat(name); os.IsNotExist(err) {
		return "", nil
	}
	sealed, err := safefile.Read(filepath.Join(j.dir, name), 2048)
	if err != nil || !j.valid() {
		return "", errJournal
	}
	plain, err := j.aead.Open(nil, nil, sealed, aad)
	if err != nil || !validUploadID.Match(plain) {
		return "", errJournal
	}
	defer clear(plain)
	return string(plain), nil
}

func (j *uploadJournal) save(number int, id string) error {
	if !j.valid() || j.lock == nil || !validUploadID.MatchString(id) {
		return errUnrecorded
	}
	name, aad := j.record(number)
	// NewGCMWithRandomNonce generates and prefixes a fresh random nonce.
	sealed := j.aead.Seal(nil, nil, []byte(id), aad) // #nosec G407 -- this AEAD requires a nil nonce argument.
	f, err := j.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errUnrecorded
	}
	_, err = f.Write(sealed)
	if errors.Join(err, f.Sync(), f.Close()) != nil {
		return errUnrecorded
	}
	actual, err := j.load(number)
	if err != nil || actual != id {
		return errUnrecorded
	}
	return nil
}

// Abort has its own authorization. A publish approval, inferred remote state
// or a raw upload identifier can never authorize deletion.
func abortOne(ctx context.Context, report *Report, targets []target, state string, password []byte, number int, approval string, rt http.RoundTripper, env func(string) string) (*Report, error) {
	j, err := openJournal(state, report, password, approval != "")
	if err != nil {
		return nil, err
	}
	defer j.close()
	id, err := j.load(number)
	if err != nil || id == "" {
		return nil, errJournal
	}
	report.AbortPart = number
	report.Status = "abort_preview"
	report.UploadSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
	report.Approval, err = publishApproval(*report, targets)
	if err != nil {
		return nil, err
	}
	if approval == "" {
		return report, nil
	}
	if approval != report.Approval {
		return nil, errors.New("取消分段上传需独立批准，请核对分片编号、进度和目标")
	}
	item := &report.Parts[number-1]
	auth, err := credentials([]Object{*item}, targets, env)
	if err != nil {
		return nil, err
	}
	client := webdavClient(rt)
	defer client.CloseIdleConnections()
	m := multipartClient{ctx: ctx, client: client, auth: auth[0]}
	report.Status = "abort_unverified"
	if err = m.abort(id); err != nil {
		if ctx.Err() != nil {
			return report, ctx.Err()
		}
		return report, err
	}
	report.Status = "aborted"
	item.Status = "upload_absent"
	return report, nil
}
