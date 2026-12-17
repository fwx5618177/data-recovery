package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"data-recovery/internal/safefile"
	"data-recovery/internal/updater"
)

type options struct {
	dir, previous, repository, version, channel string
	key                                         ed25519.PublicKey
	old                                         updater.Manifest
	deltas                                      bool
	initialRollout                              *int
}

var errPrevious = errors.New("上一版渠道、版本、签名或资产不一致")

func assetMatrix(repo, version string) []updater.ReleaseAsset {
	base := "https://github.com/" + repo + "/releases/download/" + version + "/"
	var assets []updater.ReleaseAsset
	for _, p := range []struct{ os, kind, arch, ext string }{
		{"windows", "pc", "amd64", ".exe"}, {"windows", "pc", "arm64", ".exe"},
		{"darwin", "mac", "amd64", ".zip"}, {"darwin", "mac", "arm64", ".zip"},
		{"linux", "gnu", "amd64", ".tar.gz"},
	} {
		for _, product := range []string{"desktop", "cli"} {
			stem := version + "-" + p.kind + "-" + p.arch
			name := "DataRecovery-" + stem + p.ext
			if product == "cli" {
				name = "disk-cli-" + stem + ".zip"
			}
			assets = append(assets, updater.ReleaseAsset{Product: product, OS: p.os, Arch: p.arch, Name: name, URL: base + name})
		}
	}
	return assets
}

func releaseFile(name string, maxBytes int64, output io.Writer) (int64, error) {
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > maxBytes {
		return 0, fmt.Errorf("缺少有效发布文件 %q", filepath.Base(name))
	}
	f, err := safefile.OpenNoFollow(name)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.Copy(output, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return 0, err
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(st, after) || after.Size() != n || st.Size() != n || !after.ModTime().Equal(st.ModTime()) {
		return 0, errors.New("读取期间发布文件已发生变化")
	}
	return n, nil
}

func releaseHash(name string) (string, int64, error) {
	h := sha256.New()
	n, err := releaseFile(name, 1<<30, h)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func (opt options) verifyPrevious() (updater.Manifest, error) {
	old, err := opt.loadSigned(opt.previous)
	if err != nil {
		return updater.Manifest{}, err
	}
	cmp, e := updater.CompareRelease(old.Version, opt.version)
	if e != nil || cmp >= 0 || slices.Contains(old.Revoked, opt.version) {
		return updater.Manifest{}, errPrevious
	}
	return old, nil
}

func safeDeltaBase(old updater.Manifest) bool {
	return !old.Paused && !slices.Contains(old.Revoked, old.Version)
}

func (opt options) loadSigned(dir string) (updater.Manifest, error) {
	var raw, sig bytes.Buffer
	name := filepath.Join(dir, "update-"+opt.channel+".json")
	if _, err := releaseFile(name, 1<<20, &raw); err != nil {
		return updater.Manifest{}, err
	}
	if _, err := releaseFile(name+".sig", ed25519.SignatureSize, &sig); err != nil || !ed25519.Verify(opt.key, raw.Bytes(), sig.Bytes()) {
		return updater.Manifest{}, errPrevious
	}
	old, err := updater.ParseManifest(raw.Bytes())
	if err != nil {
		return updater.Manifest{}, errPrevious
	}
	channel, cerr := releaseChannel(old.Version)
	if cerr != nil || channel != opt.channel || old.Channel != opt.channel || old.Release != "" || old.ReleaseSignature != "" ||
		old.PublishedAt.After(time.Now().Add(5*time.Minute)) || old.Sequence == math.MaxInt64 || updater.ValidateManifest(old, old.PublishedAt) != nil {
		return updater.Manifest{}, errPrevious
	}
	expected := assetMatrix(opt.repository, old.Version)
	if len(old.Assets) != len(expected) {
		return updater.Manifest{}, errPrevious
	}
	// The original signatures cover the pre-rename URLs. Select one repository
	// for the entire verified manifest, including historical rollback targets.
	const formerRepo = "fwx5618177/data-recovery-win"
	if opt.repository == "fwx5618177/data-recovery" &&
		slices.Contains([]string{"v3.0.0", "v3.0.1", "v3.0.2"}, old.Version) &&
		strings.HasPrefix(old.Assets[0].URL, "https://github.com/"+formerRepo+"/") {
		expected = assetMatrix(formerRepo, old.Version)
	}
	byName := make(map[string]updater.ReleaseAsset)
	for _, a := range old.Assets {
		byName[a.Name] = a
	}
	for i, v := range expected {
		a := byName[v.Name]
		if a.Delta != nil && a.Delta.URL != a.URL+".drdelta" || a.URL != v.URL || a.Product != v.Product || a.OS != v.OS || a.Arch != v.Arch {
			return updater.Manifest{}, errPrevious
		}
		old.Assets[i] = a
	}
	return old, nil
}

func writeNew(root *os.Root, name string, data []byte) error {
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (opt options) patch(ctx context.Context, old updater.ReleaseAsset, a *updater.ReleaseAsset) error {
	base := filepath.Join(opt.previous, old.Name)
	hash, n, err := releaseHash(base)
	if err != nil || hash != old.SHA256 || n != old.SizeBytes {
		return errPrevious
	}
	if a.SHA256 == hash {
		return nil
	}
	out := filepath.Join(opt.dir, a.Name+".drdelta")
	d, err := updater.GenerateDelta(ctx, base, filepath.Join(opt.dir, a.Name), out)
	if err != nil {
		return err
	}
	if d.BaseSHA256 != old.SHA256 {
		return errPrevious
	}
	if d.SizeBytes >= a.SizeBytes {
		return os.Remove(out)
	}
	dir, err := os.MkdirTemp("", "dr-delta-check-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err = updater.ApplyDelta(ctx, base, out, filepath.Join(dir, "check"), a.SizeBytes, a.SHA256); err != nil {
		return err
	}
	d.URL = a.URL + ".drdelta"
	a.Delta = &d
	return nil
}

func (opt options) sign(ctx context.Context, priv ed25519.PrivateKey) error {
	if !priv.Public().(ed25519.PublicKey).Equal(opt.key) {
		return errKey
	}
	root, err := os.OpenRoot(opt.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	now := time.Now().UTC().Truncate(time.Second)
	m := updater.Manifest{Schema: 1, Channel: opt.channel, Version: opt.version, PublishedAt: now, ExpiresAt: now.Add(365 * 24 * time.Hour), Rollout: 100, Sequence: max(now.Unix(), opt.old.Sequence+1), Assets: assetMatrix(opt.repository, opt.version),
		Revoked: opt.old.Revoked, MinimumVersion: opt.old.MinimumVersion}
	if opt.initialRollout != nil {
		m.Rollout = *opt.initialRollout
		if m.Rollout < 0 || m.Rollout > 100 {
			return errors.New("灰度比例必须为 0–100")
		}
	}
	if slices.Contains(m.Revoked, m.Version) {
		return errors.New("禁止发布已撤销版本")
	}
	sums := map[string]string{}
	for i := range m.Assets {
		if err = ctx.Err(); err != nil {
			return err
		}
		a := &m.Assets[i]
		name := filepath.Join(opt.dir, a.Name)
		a.SHA256, a.SizeBytes, err = releaseHash(name)
		if err != nil {
			return err
		}
		if err = updater.ValidateReleasePackage(name, *a); err != nil {
			return fmt.Errorf("安装包 %s 不可用: %w", a.Name, err)
		}
		sums[a.Name] = a.SHA256
	}
	// Manual macOS disk images and OS-managed Linux packages are signed in the checksum list only.
	v := strings.TrimPrefix(opt.version, "v")
	extra := []string{
		"DataRecovery-" + opt.version + "-mac-arm64.dmg", "DataRecovery-" + opt.version + "-mac-amd64.dmg",
		"data-recovery_" + v + "_amd64.deb", "data-recovery-" + v + "-1.x86_64.rpm"}
	files, err := os.ReadDir(opt.dir)
	if err != nil {
		return err
	}
	for _, f := range files {
		if _, known := sums[f.Name()]; known {
			continue
		}
		if !slices.Contains(extra, f.Name()) {
			return fmt.Errorf("意外的发布文件 %q", f.Name())
		}
		sum, _, err := releaseHash(filepath.Join(opt.dir, f.Name()))
		if err != nil {
			return err
		}
		sums[f.Name()] = sum
	}
	if opt.deltas && safeDeltaBase(opt.old) {
		if len(opt.old.Assets) != len(m.Assets) {
			return errPrevious
		}
		for i := range m.Assets {
			a := &m.Assets[i]
			if err = opt.patch(ctx, opt.old.Assets[i], a); err != nil {
				return err
			}
			if a.Delta != nil {
				sums[a.Name+".drdelta"] = a.Delta.SHA256
			}
		}
	}
	if err = updater.ValidateManifest(m, now); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKIXPublicKey(opt.key)
	if err != nil {
		return err
	}
	pub := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	name := "update-" + m.Channel + ".json"
	sig := ed25519.Sign(priv, raw)
	if !ed25519.Verify(opt.key, raw, sig) {
		return errKey
	}
	for leaf, b := range map[string][]byte{name: raw, name + ".sig": sig, "release_pubkey.pem": pub} {
		if err = writeNew(root, leaf, b); err != nil {
			return err
		}
		sums[leaf] = fmt.Sprintf("%x", sha256.Sum256(b))
	}
	var names []string
	for leaf := range sums {
		names = append(names, leaf)
	}
	slices.Sort(names)
	var lines bytes.Buffer
	for _, leaf := range names {
		if err = ctx.Err(); err != nil {
			return err
		}
		hash, _, e := releaseHash(filepath.Join(opt.dir, leaf))
		if e != nil || hash != sums[leaf] {
			return errors.New("发布前核对文件摘要失败")
		}
		fmt.Fprintf(&lines, "%s  %s\n", hash, leaf)
	}
	sumSig := ed25519.Sign(priv, lines.Bytes())
	if err = updater.VerifySHA256SUMSSignature(lines.Bytes(), sumSig, pub); err != nil {
		return err
	}
	if err = writeNew(root, "SHA256SUMS.txt", lines.Bytes()); err != nil {
		return err
	}
	return writeNew(root, "SHA256SUMS.txt.sig", sumSig)
}
