package updater

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"data-recovery/internal/safefile"
)

// Pending describes a signed package, never an executable to launch directly.
// No keys or caller-supplied installation targets are trusted from this file.
type Pending struct {
	Version    string `json:"version"`
	BinaryPath string `json:"binaryPath"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"sizeBytes"`
	StagedAt   string `json:"stagedAt"`
	Product    string `json:"product"`
	AssetName  string `json:"assetName"`
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	URL        string `json:"url"`
	Manifest   string `json:"manifest"`
	Signature  string `json:"signature"`
	Channel    string `json:"channel"`
	BasePath   string `json:"basePath,omitempty"`
	Delta      *Delta `json:"delta,omitempty"`
}

const (
	pendingName    = "pending.json"
	stateName      = "installation.json"
	maxRecordBytes = 16 << 20
)

var (
	errInvalidUpdate = errors.New("无效的更新包、产品或本地更新记录")
	errUnsafePath    = errors.New("[UPDATE_UNSAFE_PATH] 更新目录的链接、所有者或权限未通过校验。请从发布页手动安装。")
)

func validComponent(s string) bool {
	return safeName.MatchString(s) && filepath.IsLocal(s) && !strings.HasSuffix(s, ".")
}
func configDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", errUnsafePath
	}
	return dir, nil
}

// Use a distinct namespace. The pre-v2, unsigned update.pending/manifest.json
// is never loaded, migrated or executed.
func PendingDirFor(product string) (string, error) {
	if !validProduct(product) {
		return "", errInvalidUpdate
	}
	base, err := configDir()
	if err != nil {
		return "", err
	}
	return ensurePrivateDir(filepath.Join(base, "data-recovery", "updates-v2", product))
}
func ManifestPathFor(product string) (string, error) {
	dir, err := PendingDirFor(product)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, pendingName), nil
}
func PendingDir() (string, error)    { return PendingDirFor("desktop") }
func ManifestPath() (string, error)  { return ManifestPathFor("desktop") }
func LoadPending() (*Pending, error) { return LoadPendingFor("desktop") }
func ClearPending() error            { return ClearPendingFor("desktop") }

func PackageDir(product, version string) (string, error) {
	if !versionPattern.MatchString(version) {
		return "", errInvalidUpdate
	}
	dir, err := PendingDirFor(product)
	if err != nil {
		return "", err
	}
	return ensurePrivateDir(filepath.Join(dir, version))
}

func OpenPackage(p Pending) (*os.File, error) {
	if !validProduct(p.Product) || !versionPattern.MatchString(p.Version) || !validComponent(p.AssetName) {
		return nil, errInvalidUpdate
	}
	base, err := PendingDirFor(p.Product)
	if err != nil {
		return nil, err
	}
	expected := filepath.Join(base, p.Version, p.AssetName)
	if p.BinaryPath != expected {
		return nil, errInvalidUpdate
	}
	if _, err = secureDirectory(filepath.Dir(expected)); err != nil {
		return nil, err
	}
	return payloadOpen(expected)
}

// Normalize only OS aliases. Do not silently turn a link or a reparse point
// into permission to update a different directory.
func secureDirectory(path string) (string, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errUnsafePath
	}
	expected, err := safefile.ExpandLocalName(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	if resolved != expected && !(runtime.GOOS == "windows" && strings.EqualFold(resolved, expected)) {
		return "", errUnsafePath
	}
	st, err := os.Lstat(resolved)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || !trustedDirectory(resolved, st) {
		return "", errUnsafePath
	}
	return resolved, nil
}

func ensurePrivateDir(path string) (string, error) {
	dir, err := secureDirectory(path)
	if !os.IsNotExist(err) {
		return dir, err
	}
	parent := filepath.Dir(path)
	if parent == path {
		return "", errUnsafePath
	}
	parent, err = ensurePrivateDir(parent)
	if err != nil {
		return "", err
	}
	root, err := payloadDirectory(parent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := filepath.Base(path)
	if err = root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	return secureDirectory(filepath.Join(parent, name))
}

func writeRecord(product, name string, value any) error {
	if !validComponent(name) || !strings.HasSuffix(name, ".json") {
		return errInvalidUpdate
	}
	dir, err := PendingDirFor(product)
	if err != nil {
		return err
	}
	root, err := payloadDirectory(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := json.Marshal(value)
	if err != nil || len(data) > maxRecordBytes {
		return errInvalidUpdate
	}
	tmp := ".writing-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if st, e := root.Lstat(name); e == nil && !st.Mode().IsRegular() || e != nil && !os.IsNotExist(e) {
		return errUnsafePath
	}
	return root.Rename(tmp, name)
}
func readRecord(product, name string, value any) error {
	if !validComponent(name) || !strings.HasSuffix(name, ".json") {
		return errInvalidUpdate
	}
	dir, err := PendingDirFor(product)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if _, err = os.Lstat(path); err != nil {
		return err
	}
	f, err := payloadOpen(path)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err != nil || len(data) > maxRecordBytes {
		return errInvalidUpdate
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		return errInvalidUpdate
	}
	return nil
}

func validateRecord(p Pending) error {
	if p.Manifest == "" || p.Signature == "" || p.SizeBytes <= 0 || len(p.SHA256) != 64 {
		return errInvalidUpdate
	}
	file, err := OpenPackage(p)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() != p.SizeBytes {
		return errInvalidUpdate
	}
	return nil
}
func SavePending(p Pending) error {
	if err := validateRecord(p); err != nil {
		return fmt.Errorf("保存更新: %w", err)
	}
	return writeRecord(p.Product, pendingName, p)
}
func LoadPendingFor(product string) (*Pending, error) {
	var p Pending
	err := readRecord(product, pendingName, &p)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.Product != product {
		return nil, errInvalidUpdate
	}
	if err = validateRecord(p); err != nil {
		if os.IsNotExist(err) {
			return nil, errPayload
		}
		return nil, err
	}
	return &p, nil
}
func ClearPendingFor(product string) error {
	dir, err := PendingDirFor(product)
	if err != nil {
		return err
	}
	root, err := payloadDirectory(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.Remove(pendingName); os.IsNotExist(err) {
		return nil
	}
	return err
}

// lockUpdate is released by closing the handle, including on process death.
// Never unlink a lock file: a second opener must lock the same object.
func lockUpdate(product, name string) (func(), error) {
	if !validComponent(name) || !strings.HasSuffix(name, ".lock") {
		return nil, errInvalidUpdate
	}
	dir, err := PendingDirFor(product)
	if err != nil {
		return nil, err
	}
	return lockInDirectory(dir, name)
}
func lockInDirectory(dir, name string) (func(), error) {
	root, err := payloadDirectory(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if os.IsExist(err) {
		f, err = safefile.OpenNoFollow(filepath.Join(dir, name))
	}
	if err != nil {
		return nil, err
	}
	closeFile := func() { _ = f.Close() }
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !payloadSingleLink(f) {
		closeFile()
		return nil, errUnsafePath
	}
	if err = acquireInstallLock(f); err != nil {
		closeFile()
		return nil, fmt.Errorf("另一个更新任务正在运行: %w", err)
	}
	now, err := root.Lstat(name)
	if err != nil || !os.SameFile(now, st) {
		closeFile()
		return nil, errUnsafePath
	}
	return closeFile, nil
}
