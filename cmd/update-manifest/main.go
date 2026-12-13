// Command update-manifest signs a complete, local release. It has no network
// client. CI retrieves a previous release only after authenticating its index.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"

	"data-recovery/internal/updater"
)

var (
	repositoryPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}/[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)
	controlPattern    = regexp.MustCompile(`^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`)
	errKey            = errors.New("需要有效且与固定公钥配对的 Ed25519 发行密钥")
)

func releaseChannel(version string) (string, error) {
	if _, err := updater.CompareRelease(version, version); err != nil {
		return "", err
	}
	switch {
	case strings.Contains(version, "-canary."):
		return "canary", nil
	case strings.Contains(version, "-"):
		return "beta", nil
	default:
		return "stable", nil
	}
}

func releasePublic(b64 string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err != nil || base64.StdEncoding.EncodeToString(raw) != b64 {
		return nil, errKey
	}
	block, rest := pem.Decode(bytes.TrimSpace(raw))
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 || !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("-----BEGIN PUBLIC KEY-----")) {
		return nil, errKey
	}
	pub, err := x509.ParsePKIXPublicKey(block.Bytes)
	key, ok := pub.(ed25519.PublicKey)
	if err != nil || !ok {
		return nil, errKey
	}
	return key, nil
}

// update-control keygen emits standard Base64 of the raw 32-byte online
// public key. Never broaden the accepted format of the release key.
func controlPublic(b64 string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err == nil && len(raw) == ed25519.PublicKeySize && base64.StdEncoding.EncodeToString(raw) == b64 {
		return ed25519.PublicKey(raw), nil
	}
	return releasePublic(b64)
}

func releasePrivate(text string, key ed25519.PublicKey) (ed25519.PrivateKey, error) {
	raw := bytes.TrimSpace([]byte(text))
	defer clear(raw)
	block, rest := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" || len(rest) != 0 || !bytes.HasPrefix(raw, []byte("-----BEGIN PRIVATE KEY-----")) {
		return nil, errKey
	}
	defer clear(block.Bytes)
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	priv, ok := parsed.(ed25519.PrivateKey)
	if err != nil || !ok || !priv.Public().(ed25519.PublicKey).Equal(key) {
		return nil, errKey
	}
	return priv, nil
}

func releaseConfig(repo, version, pub, control, online string) (string, ed25519.PublicKey, error) {
	if !repositoryPattern.MatchString(repo) {
		return "", nil, errors.New("需要 owner/repository")
	}
	channel, err := releaseChannel(version)
	if err != nil {
		return "", nil, err
	}
	key, err := releasePublic(pub)
	if err != nil {
		return "", nil, err
	}
	if control != "" || online != "" {
		u, e := url.Parse(control)
		k, kerr := controlPublic(online)
		if !controlPattern.MatchString(control) || e != nil || u.Hostname() == "" || u.User != nil || kerr != nil || k.Equal(key) {
			return "", nil, errors.New("灰度服务需要 HTTPS 地址和独立的 Ed25519 公钥")
		}
	}
	return channel, key, nil
}

func run(ctx context.Context) error {
	version := flag.String("version", "", "vX.Y.Z, optionally -beta.N, -rc.N or -canary.N")
	repo := flag.String("repository", "", "GitHub owner/repository")
	dir := flag.String("dir", "dist", "directory containing all ten release assets")
	previous := flag.String("previous", "", "directory containing signed previous channel metadata")
	deltas := flag.Bool("deltas", false, "build patches using previous verified packages")
	check := flag.Bool("check", false, "validate version and public pins and print channel")
	baseList := flag.Bool("list-base", false, "verify previous channel and print its tag followed by asset names")
	var policy policyChange
	flag.StringVar(&policy.action, "policy", "", "change rollout, pause, resume, withdraw or rollback")
	flag.StringVar(&policy.channel, "channel", "", "expected channel for a policy change")
	flag.Int64Var(&policy.expect, "expect", 0, "expected current channel sequence")
	flag.StringVar(&policy.minimum, "minimum", "", "minimum client tag, or none to clear")
	flag.IntVar(&policy.rollout, "rollout", -1, "percentage 0-100 for rollout or initial publication")
	flag.StringVar(&policy.bad, "bad-version", "", "current bad version to revoke")
	flag.StringVar(&policy.target, "target-version", "", "rollback destination tag")
	flag.StringVar(&policy.targetDir, "target-dir", "", "directory containing original rollback target JSON and signature")
	flag.Parse()
	if flag.NArg() != 0 || *check && *baseList || (*deltas || *baseList) && *previous == "" {
		return errors.New("请检查发布参数")
	}
	if policy.action != "" {
		if *check || *baseList || *deltas || *version != "" || *previous == "" {
			return errors.New("渠道操作参数冲突")
		}
		return policy.run(*repo, *previous, *dir)
	}
	if policy.channel != "" || policy.expect != 0 || policy.minimum != "" || policy.bad != "" || policy.target != "" || policy.targetDir != "" || policy.rollout < -1 || policy.rollout > 100 {
		return errors.New("发布参数中混入渠道操作")
	}
	channel, key, err := releaseConfig(*repo, *version, os.Getenv("RELEASE_PUBKEY_B64"), os.Getenv("UPDATE_CONTROL_URL"), os.Getenv("UPDATE_CONTROL_PUBKEY_B64"))
	if err != nil {
		return err
	}
	if *check {
		fmt.Println(channel)
		return nil
	}
	opt := options{repository: *repo, version: *version, channel: channel, key: key, deltas: *deltas}
	if policy.rollout >= 0 {
		opt.initialRollout = &policy.rollout
	}
	if opt.dir, err = filepath.Abs(*dir); err != nil {
		return err
	}
	if *previous != "" {
		if opt.previous, err = filepath.Abs(*previous); err != nil {
			return err
		}
		if opt.previous == opt.dir {
			return errors.New("新旧发布目录必须分开")
		}
		if opt.old, err = opt.verifyPrevious(); err != nil {
			return err
		}
	}
	if *baseList {
		fmt.Println(opt.old.Version)
		if !safeDeltaBase(opt.old) {
			return nil
		}
		for _, a := range opt.old.Assets {
			fmt.Println(a.Name)
		}
		return nil
	}
	priv, err := releasePrivate(os.Getenv("RELEASE_SIGNING_KEY"), key)
	if err != nil {
		return err
	}
	defer clear(priv)
	return opt.sign(ctx, priv)
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
