// Package updatecontrol manages local rollout state for signed update feeds.
package updatecontrol

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"data-recovery/internal/safefile"
)

var errKey = errors.New("invalid Ed25519 key, encoding or permissions")

// ParsePublic accepts a raw key, standard base64 or a PKIX PEM public key.
func ParsePublic(raw []byte) (ed25519.PublicKey, error) {
	if len(raw) == ed25519.PublicKeySize {
		return ed25519.PublicKey(bytes.Clone(raw)), nil
	}
	if b, rest := pem.Decode(raw); b != nil && len(bytes.TrimSpace(rest)) == 0 && b.Type == "PUBLIC KEY" {
		k, err := x509.ParsePKIXPublicKey(b.Bytes)
		if key, ok := k.(ed25519.PublicKey); err == nil && ok {
			return key, nil
		}
		return nil, errKey
	}
	data, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(raw)))
	if err != nil || len(data) != ed25519.PublicKeySize {
		return nil, errKey
	}
	return ed25519.PublicKey(data), nil
}

func parsePrivate(raw []byte) (ed25519.PrivateKey, error) {
	if b, rest := pem.Decode(raw); b != nil && len(bytes.TrimSpace(rest)) == 0 && b.Type == "PRIVATE KEY" {
		defer clear(b.Bytes)
		k, err := x509.ParsePKCS8PrivateKey(b.Bytes)
		if key, ok := k.(ed25519.PrivateKey); err == nil && ok {
			return key, nil
		}
		return nil, errKey
	}
	buf := make([]byte, base64.StdEncoding.DecodedLen(len(raw)))
	defer clear(buf)
	n, err := base64.StdEncoding.Decode(buf, bytes.TrimSpace(raw))
	if err != nil || n != ed25519.SeedSize {
		return nil, errKey
	}
	return ed25519.NewKeyFromSeed(buf[:n]), nil
}

func privatePath(path string, dir bool) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil || strings.HasPrefix(filepath.ToSlash(abs), "//") {
		return "", errKey
	}
	expected, err := safefile.ExpandLocalName(abs)
	if err != nil {
		return "", errKey
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil || resolved != expected {
		return "", errKey
	}
	s, err := os.Lstat(resolved)
	if err != nil || (dir && !s.IsDir()) || (!dir && !s.Mode().IsRegular()) ||
		(runtime.GOOS != "windows" && s.Mode().Perm()&0077 != 0) {
		return "", errKey
	}
	return resolved, nil
}

// LoadKey requires exactly one source. Windows operators must use a service
// environment secret because POSIX permission bits cannot validate Windows ACLs.
func LoadKey(path string) (ed25519.PrivateKey, error) {
	env, exists := os.LookupEnv("DR_CONTROL_KEY")
	if exists && path != "" {
		return nil, errKey
	}
	if exists {
		b := []byte(env)
		defer clear(b)
		return parsePrivate(b)
	}
	if path == "" || runtime.GOOS == "windows" {
		return nil, errKey
	}
	path, err := privatePath(path, false)
	if err != nil {
		return nil, err
	}
	f, err := safefile.OpenNoFollow(path)
	if err != nil {
		return nil, errKey
	}
	defer f.Close()
	if s, err := f.Stat(); err != nil || !s.Mode().IsRegular() || s.Mode().Perm()&0077 != 0 || s.Size() > 4096 {
		return nil, errKey
	}
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	defer clear(raw)
	if err != nil || len(raw) > 4096 {
		return nil, errKey
	}
	return parsePrivate(raw)
}

// GenerateKey writes a fresh base64 seed with exclusive creation. The caller
// receives only its public key for provisioning.
func GenerateKey(path string) (ed25519.PublicKey, error) {
	if path == "" || runtime.GOOS == "windows" {
		return nil, errKey
	}
	dir, err := privatePath(filepath.Dir(path), true)
	if err != nil {
		return nil, err
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	encoded := base64.StdEncoding.AppendEncode(nil, key[:ed25519.SeedSize])
	defer clear(encoded)
	f, err := os.OpenFile(filepath.Join(dir, filepath.Base(path)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	_, err = f.Write(encoded)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return nil, err
	}
	return pub, nil
}
