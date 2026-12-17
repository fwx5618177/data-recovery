package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"time"
)

var (
	ControlURL       string
	DefaultChannel   = "stable"
	ErrNoUpdate      = errors.New("当前渠道没有适合本机的更新")
	ErrPolicyChanged = errors.New("更新策略已变更，请重新检查")
)

type Preferences struct {
	Channel         string `json:"channel"`
	Mode            string `json:"mode"`
	IntervalMinutes int    `json:"intervalMinutes"`
	Telemetry       bool   `json:"telemetry"`
}

type Client struct {
	Product, Owner, Repo string
	transport            http.RoundTripper
}

type UpdateStatus struct {
	Settings          Preferences    `json:"settings"`
	Version           string         `json:"version"`
	Product           string         `json:"product"`
	DeviceID          string         `json:"deviceId"`
	Bucket            int            `json:"bucket"`
	Managed           bool           `json:"managed"`
	Disabled          bool           `json:"disabled"`
	LastInstall       *InstallStatus `json:"lastInstall,omitempty"`
	RollbackAvailable bool           `json:"rollbackAvailable"`
	RollbackDownload  string         `json:"rollbackDownload,omitempty"`
	PendingInvalid    bool           `json:"pendingInvalid,omitempty"`
	PendingVersion    string         `json:"pendingVersion,omitempty"`
}

func autoDisabled() bool              { return os.Getenv("DATA_RECOVERY_NO_AUTO_UPDATE") == "1" }
func (p Preferences) Automatic() bool { return !autoDisabled() && p.Mode != "off" }
func (p Preferences) Downloads() bool { return p.Automatic() && p.Mode != "notify" }
func (p Preferences) Installs() bool {
	return p.Automatic() && (p.Mode == "silent" || p.Mode == "idle")
}

func validateSettings(p Preferences) error {
	if !validChannel(p.Channel) || !slices.Contains([]string{"off", "notify", "download", "silent", "idle"}, p.Mode) || p.IntervalMinutes < 15 || p.IntervalMinutes > 10080 {
		return errors.New("无效的更新渠道、模式或检查间隔（15–10080 分钟）")
	}
	if p.Telemetry && ControlURL == "" {
		return errors.New("此构建没有配置统计服务")
	}
	return nil
}

func Settings(product string) (Preferences, error) {
	var p Preferences
	e := readRecord(product, "settings.json", &p)
	if os.IsNotExist(e) {
		p = Preferences{Channel: DefaultChannel, Mode: "silent", IntervalMinutes: 360}
		if product == "cli" {
			p.Mode = "off"
		}
	} else if e != nil {
		return p, e
	}
	if ControlURL == "" {
		p.Telemetry = false
	}
	return p, validateSettings(p)
}

func SetSettings(product string, p Preferences) error {
	if e := validateSettings(p); e != nil {
		return e
	}
	release, e := lockUpdate(product, "client.lock")
	if e != nil {
		return e
	}
	defer release()
	prev, e := Settings(product)
	if e != nil {
		return e
	}
	if prev.Channel != p.Channel {
		if e = ClearPendingFor(product); e != nil {
			return e
		}
	}
	if !p.Telemetry || p.Channel != prev.Channel {
		if e = writeRecord(product, "event.json", eventRecord{}); e != nil {
			return e
		}
	}
	return writeRecord(product, "settings.json", p)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func installationID(product string) (string, error) {
	release, e := lockUpdate(product, "identity.lock")
	if e != nil {
		return "", e
	}
	defer release()
	var id string
	err := readRecord(product, "id.json", &id)
	if os.IsNotExist(err) {
		id = randomHex(32)
		err = writeRecord(product, "id.json", id)
	}
	if err != nil {
		return "", err
	}
	if !hexDigest.MatchString(id) {
		return "", errManifest
	}
	return id, nil
}

func Status(product string) (*UpdateStatus, error) {
	p, e := Settings(product)
	if e != nil {
		return nil, e
	}
	id, e := installationID(product)
	if e != nil {
		return nil, e
	}
	last, e := LastInstall(product)
	if e != nil {
		return nil, e
	}
	s := &UpdateStatus{Settings: p, Version: Version, Product: product, DeviceID: id, Bucket: cohort(id, p.Channel), Managed: ControlURL != "", Disabled: autoDisabled(), LastInstall: last, RollbackAvailable: RollbackAvailable(product)}
	pending, e := Staged(product)
	if e != nil {
		s.PendingInvalid = true
		return s, nil
	}
	if pending != nil {
		s.PendingVersion = pending.Version
	}
	return s, nil
}

type offer struct {
	CheckResult
	manifest               Manifest
	raw, signature, ticket string
	asset                  ReleaseAsset
}

func controlBase() (string, error) {
	base := strings.TrimSuffix(ControlURL, "/")
	u, e := url.Parse(base)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || u.RawQuery != "" || !(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return "", errors.New("灰度服务须使用 HTTPS 或本机回环地址")
	}
	return base, nil
}

func (c Client) metadata(ctx context.Context, addr string, controlled bool) ([]byte, http.Header, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if e != nil {
		return nil, nil, e
	}
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("User-Agent", "DataRecovery-updater")
	h := http.Client{Transport: c.httpTransport(), Timeout: 12 * time.Second, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		host := next.URL.Hostname()
		if controlled || len(via) > 4 || next.URL.Scheme != "https" || next.URL.User != nil || next.URL.Port() != "" || !(host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com")) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	resp, e := h.Do(req)
	if e != nil {
		return nil, nil, errors.New("无法连接更新源")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("更新源返回 HTTP %d", resp.StatusCode)
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, manifestLimit+1))
	if e != nil || len(raw) > manifestLimit {
		return nil, nil, errManifest
	}
	return raw, resp.Header, nil
}

func (c Client) feed(ctx context.Context, channel string) (raw []byte, signature, ticket string, err error) {
	if !validProduct(c.Product) || !validChannel(channel) {
		return nil, "", "", errManifest
	}
	if ControlURL != "" {
		base, e := controlBase()
		if e != nil {
			return nil, "", "", e
		}
		body, h, e := c.metadata(ctx, base+"/v1/manifest/"+channel, true)
		if e != nil {
			return nil, "", "", e
		}
		return body, h.Get("X-Update-Signature"), h.Get("X-Update-Ticket"), nil
	}
	if !safeName.MatchString(c.Owner) || !safeName.MatchString(c.Repo) {
		return nil, "", "", errors.New("未配置签名发布仓库")
	}
	// Published channel pointers are updated only after complete releases.
	return c.githubRelease(ctx, "updates-"+channel, channel)
}
func (c Client) githubRelease(ctx context.Context, tag, channel string) ([]byte, string, string, error) {
	if !safeName.MatchString(c.Owner) || !safeName.MatchString(c.Repo) || !safeName.MatchString(tag) || !validChannel(channel) {
		return nil, "", "", errManifest
	}
	base := "https://github.com/" + c.Owner + "/" + c.Repo + "/releases/download/" + tag + "/update-" + channel + ".json"
	body, _, e := c.metadata(ctx, base, false)
	if e != nil {
		return nil, "", "", e
	}
	sig, _, e := c.metadata(ctx, base+".sig", false)
	if e != nil {
		return nil, "", "", e
	}
	return body, base64.StdEncoding.EncodeToString(sig), "", nil
}

type highWater struct {
	Sequence       int64    `json:"sequence"`
	Digest         string   `json:"digest"`
	Revoked        []string `json:"revoked"`
	MinimumVersion string   `json:"minimumVersion,omitempty"`
}

func policyState(product string, m Manifest, advance bool) error {
	unlock, e := lockUpdate(product, "policy.lock")
	if e != nil {
		return e
	}
	defer unlock()
	record := "policy-" + m.Channel + ".json"
	var last highWater
	if e = readRecord(product, record, &last); e != nil && !os.IsNotExist(e) {
		return e
	}
	if ControlURL != "" {
		m.PublishedAt = time.Time{}
		m.ExpiresAt = time.Time{}
	}
	b, e := json.Marshal(m)
	if e != nil {
		return e
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(b))
	// A static client can install the first managed build from GitHub.
	// The controller's first lease may have the exact source sequence. Permit
	// this transition once and only for the identical embedded signed release.
	upgradeToManaged := false
	if advance && ControlURL != "" && m.Sequence == last.Sequence && last.Digest != digest {
		if source, err := ParseManifest([]byte(m.Release)); err == nil && source.Sequence == last.Sequence {
			canonical, err := json.Marshal(source)
			upgradeToManaged = err == nil && fmt.Sprintf("%x", sha256.Sum256(canonical)) == last.Digest
		}
	}
	if m.Sequence < last.Sequence || m.Sequence == last.Sequence && last.Digest != digest && !upgradeToManaged {
		return errors.New("更新策略序号回退或内容冲突")
	}
	if !advance && last.Sequence != m.Sequence {
		return ErrPolicyChanged
	}
	if m.Sequence > last.Sequence || upgradeToManaged {
		revoked := append(slices.Clone(last.Revoked), m.Revoked...)
		slices.Sort(revoked)
		return writeRecord(product, record, highWater{Sequence: m.Sequence, Digest: digest, Revoked: slices.Compact(revoked), MinimumVersion: m.MinimumVersion})
	}
	return nil
}

func releaseTarget(m Manifest, product string) (ReleaseAsset, error) {
	for _, a := range m.Assets {
		if a.Product == product && a.OS == runtime.GOOS && a.Arch == runtime.GOARCH {
			return a, nil
		}
	}
	return ReleaseAsset{}, errors.New("该渠道没有当前系统、架构和产品对应的更新包")
}

func (c Client) inspect(ctx context.Context) (*offer, error) {
	prefs, e := Settings(c.Product)
	if e != nil {
		return nil, e
	}
	raw, sig, ticket, e := c.feed(ctx, prefs.Channel)
	if e != nil {
		return nil, e
	}
	m, e := signedRelease(raw, sig, ControlURL != "", false, time.Now())
	if e != nil {
		return nil, e
	}
	if m.Channel != prefs.Channel {
		return nil, ErrPolicyChanged
	}
	id, e := installationID(c.Product)
	if e != nil {
		return nil, e
	}
	if e = policyState(c.Product, m, true); e != nil {
		return nil, e
	}
	var policy highWater
	if e = readRecord(c.Product, "policy-"+m.Channel+".json", &policy); e != nil {
		return nil, e
	}
	m.Revoked = policy.Revoked
	ok, required, rollback, reason := decision(m, Version, id)
	r := CheckResult{CurrentVersion: Version, LatestVersion: m.Version, ReleaseNotes: m.Notes, HasUpdate: ok, Channel: m.Channel, Required: required, Rollback: rollback, Reason: reason, Rollout: m.Rollout, Sequence: m.Sequence, Assets: []Asset{}}
	if safeName.MatchString(c.Owner) && safeName.MatchString(c.Repo) {
		r.DownloadPage = "https://github.com/" + c.Owner + "/" + c.Repo + "/releases/tag/" + m.Version
	}
	a, e := releaseTarget(m, c.Product)
	if e != nil && ok {
		return nil, e
	}
	if ok {
		r.Assets = []Asset{{Name: a.Name, Size: a.SizeBytes, DownloadURL: a.URL}}
	}
	return &offer{r, m, string(raw), sig, ticket, a}, nil
}

func (c Client) Check(ctx context.Context) (*CheckResult, error) {
	o, e := c.inspect(ctx)
	if e != nil {
		return nil, e
	}
	return &o.CheckResult, nil
}
func (c Client) cachePackage(ctx context.Context, o *offer, progress func(DownloadProgress), historical bool) (*Pending, error) {
	a := o.asset
	dir, e := PackageDir(c.Product, o.LatestVersion)
	if e != nil {
		return nil, e
	}
	p := Pending{Product: c.Product, Version: o.LatestVersion, Channel: o.Channel, AssetName: a.Name, OS: a.OS, Arch: a.Arch, URL: a.URL, SizeBytes: a.SizeBytes, SHA256: a.SHA256, Delta: a.Delta, Manifest: o.raw, Signature: o.signature, StagedAt: time.Now().UTC().Format(time.RFC3339Nano), BinaryPath: filepath.Join(dir, a.Name)}
	if a.Delta != nil {
		if old, err := InstalledPackage(c.Product); err == nil && old != nil && old.SHA256 == a.Delta.BaseSHA256 {
			p.BasePath = old.BinaryPath
		}
	}
	downloaded := false
	if existing, err := OpenPackage(p); err == nil {
		// A completed payload may outlive a declined update or an interrupted install.
		// Reuse only after authenticating against the newly checked policy below.
		_ = existing.Close()
	} else if !os.IsNotExist(err) {
		return nil, err
	} else if e = fetchPackage(ctx, p, progress, c.httpTransport()); e != nil {
		c.reportFailure(ctx, o)
		return nil, e
	} else {
		downloaded = true
	}
	p.BasePath = ""
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if e = verifyCached(p, historical); e != nil {
		if !downloaded && !historical && errors.Is(e, errPayload) {
			quarantineDownload(p)
		}
		return nil, e
	}
	if downloaded {
		_ = markDownloadedPackage(p)
	}
	if historical {
		return &p, nil
	}
	if e = SavePending(p); e != nil {
		return nil, e
	}
	auditLog("staged", "product", p.Product, "version", p.Version)
	return &p, nil
}

// Never accept an arbitrary URL, filename or architecture from a renderer.
func (c Client) Stage(ctx context.Context, version string, progress func(DownloadProgress)) (*Pending, error) {
	return c.stageVersion(ctx, version, progress, false)
}
func (c Client) stageVersion(ctx context.Context, version string, progress func(DownloadProgress), automatic bool) (*Pending, error) {
	release, e := lockUpdate(c.Product, "client.lock")
	if e != nil {
		return nil, e
	}
	defer release()
	if automatic {
		prefs, err := Settings(c.Product)
		if err != nil {
			return nil, err
		}
		if !prefs.Downloads() {
			return nil, ErrNoUpdate
		}
	}
	o, e := c.inspect(ctx)
	if e != nil {
		return nil, e
	}
	if !o.HasUpdate || automatic && !AutomaticAllowed(c.Product, o.LatestVersion, o.Required) {
		return nil, ErrNoUpdate
	}
	if version != "" && version != o.LatestVersion {
		return nil, ErrPolicyChanged
	}
	p, e := c.cachePackage(ctx, o, progress, false)
	if e == nil && !automatic {
		_ = writeRecord(c.Product, "declined.json", "")
	}
	return p, e
}

// Refresh the policy before applying even a previously staged download.
// An unreachable endpoint delays installation, never the user's work.
func (c Client) Apply(ctx context.Context) error {
	return c.apply(ctx, false, false)
}
func (c Client) apply(ctx context.Context, automatic, idle bool) error {
	unlock, e := lockUpdate(c.Product, "client.lock")
	if e != nil {
		return e
	}
	defer unlock()
	if automatic {
		prefs, err := Settings(c.Product)
		if err != nil {
			return err
		}
		if !prefs.Installs() || idle && prefs.Mode != "idle" {
			return ErrNoUpdate
		}
	}
	p, e := LoadPendingFor(c.Product)
	if e != nil {
		return e
	}
	if p == nil {
		return ErrNoUpdate
	}
	o, e := c.inspect(ctx)
	if e != nil {
		return e
	}
	if !o.HasUpdate || o.LatestVersion != p.Version || o.asset.SHA256 != p.SHA256 || o.Channel != p.Channel || o.asset.Name != p.AssetName {
		if err := ClearPendingFor(c.Product); err != nil {
			return err
		}
		return ErrPolicyChanged
	}
	if automatic && !AutomaticAllowed(c.Product, o.LatestVersion, o.Required) {
		return ErrNoUpdate
	}
	p.Manifest, p.Signature = o.raw, o.signature
	p.URL, p.Delta = o.asset.URL, o.asset.Delta
	if e = VerifyPending(*p); e != nil {
		if errors.Is(e, errPayload) {
			quarantineDownload(*p)
			_ = ClearPendingFor(c.Product)
			return errors.Join(e, ErrPolicyChanged)
		}
		return e
	}
	if e = SavePending(*p); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	recorded := c.remember(o)
	err := StartUpdate(c.Product)
	if err != nil && recorded {
		_ = c.emit(ctx, "failed")
	}
	return err
}

func VerifyPending(p Pending) error    { return verifyCached(p, false) }
func VerifyHistorical(p Pending) error { return verifyCached(p, true) }
func verifyCached(p Pending, historical bool) error {
	managed := ControlURL != ""
	if historical && managed {
		snapshot, e := ParseManifest([]byte(p.Manifest))
		if e != nil {
			return e
		}
		managed = snapshot.Release != ""
	}
	m, e := signedRelease([]byte(p.Manifest), p.Signature, managed, historical, time.Now())
	if e != nil {
		return e
	}
	if p.Version != m.Version || p.Channel != m.Channel {
		return errManifest
	}
	a, e := releaseTarget(m, p.Product)
	if e != nil || p.AssetName != a.Name || p.OS != a.OS || p.Arch != a.Arch || p.URL != a.URL || p.SizeBytes != a.SizeBytes || p.SHA256 != a.SHA256 || !reflect.DeepEqual(p.Delta, a.Delta) {
		return errManifest
	}
	if !historical {
		prefs, err := Settings(p.Product)
		if err != nil {
			return err
		}
		id, err := installationID(p.Product)
		if err != nil {
			return err
		}
		var policy highWater
		if err = readRecord(p.Product, "policy-"+m.Channel+".json", &policy); err != nil {
			return err
		}
		candidate := m
		candidate.Revoked = policy.Revoked
		ok, _, _, _ := decision(candidate, Version, id)
		if !ok || prefs.Channel != m.Channel {
			return ErrPolicyChanged
		}
		if err = policyState(p.Product, m, false); err != nil {
			return err
		}
	} else {
		var state highWater
		if err := readRecord(p.Product, "policy-"+p.Channel+".json", &state); err != nil && !os.IsNotExist(err) {
			return err
		}
		if slices.Contains(state.Revoked, p.Version) || slices.Contains(m.Revoked, p.Version) || m.Paused {
			return ErrPolicyChanged
		}
	}
	f, e := OpenPackage(p)
	if e != nil {
		return e
	}
	defer f.Close()
	sha, n, e := payloadHash(context.Background(), f)
	if e != nil || sha != a.SHA256 || n != a.SizeBytes {
		return errPayload
	}
	return nil
}

func Cancel(product string) error { return Decline(product, "") }
