package updater

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errTransfer = errors.New("更新下载失败或服务器未正确响应范围请求")

// FetchPackage consumes already authenticated release metadata. It never
// publishes the payload under its final name before verifying size and hash.
func FetchPackage(ctx context.Context, p Pending, progress func(DownloadProgress)) error {
	return fetchPackage(ctx, p, progress, http.DefaultTransport)
}

func fetchPackage(ctx context.Context, p Pending, progress func(DownloadProgress), transport http.RoundTripper) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validPayload(p.SizeBytes, p.SHA256) || !releaseURL(p.URL) || !validComponent(p.AssetName) {
		return errPayload
	}
	dir, err := PackageDir(p.Product, p.Version)
	if err != nil {
		return err
	}
	if filepath.Join(dir, p.AssetName) != p.BinaryPath {
		return errPayload
	}
	root, err := payloadDirectory(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = payloadUnused(root, p.AssetName); err != nil {
		return err
	}
	client := &http.Client{Transport: transport, CheckRedirect: payloadRedirect}
	// Optional patch failure never downgrades the full package's checks.
	if d := p.Delta; d != nil && p.BasePath != "" && validPayload(d.SizeBytes, d.SHA256) && d.SizeBytes < p.SizeBytes && validPayload(1, d.BaseSHA256) && releaseURL(d.URL) {
		err = fetchDelta(ctx, client, root, p, progress)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	f, tmp, err := downloadPart(ctx, client, root, p.URL, p.SHA256, p.SizeBytes, progress)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close(); _ = root.Remove(tmp) }()
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = payloadPublish(root, f, tmp, p.AssetName); err != nil {
		return err
	}
	if progress != nil {
		progress(DownloadProgress{BytesTotal: p.SizeBytes, BytesDone: p.SizeBytes})
	}
	return nil
}

func fetchDelta(ctx context.Context, client *http.Client, root *os.Root, p Pending, progress func(DownloadProgress)) error {
	d := p.Delta
	base, err := payloadOpen(p.BasePath)
	if err != nil {
		return err
	}
	defer base.Close()
	check, _, err := payloadHash(ctx, base)
	if err != nil || !strings.EqualFold(check, d.BaseSHA256) {
		return errDelta
	}
	diff, tmp, err := downloadPart(ctx, client, root, d.URL, d.SHA256, d.SizeBytes, progress)
	if err != nil {
		return err
	}
	defer func() { _ = diff.Close(); _ = root.Remove(tmp) }()
	out, part, err := payloadTemp(root)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close(); _ = root.Remove(part) }()
	if err = applyPatch(ctx, base, diff, out, d.BaseSHA256, p.SizeBytes, p.SHA256); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = payloadPublish(root, out, part, p.AssetName); err != nil {
		return err
	}
	if progress != nil {
		progress(DownloadProgress{BytesTotal: d.SizeBytes, BytesDone: d.SizeBytes})
	}
	return nil
}

func payloadRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 || len(via) > 5 {
		return errTransfer
	}
	base, u := via[0].URL, req.URL
	if !payloadOrigin(base, u) || u.User != nil || u.Fragment != "" || u.Opaque != "" || strings.Contains(u.String(), `\`) {
		return errTransfer
	}
	req.Header.Del("Referer")
	return nil
}

func payloadOrigin(base, u *url.URL) bool {
	if base.Scheme != "https" || u.Scheme != "https" || u.Hostname() == "" {
		return false
	}
	if strings.EqualFold(base.Host, u.Host) {
		return true
	}
	// Keep private enterprise hosts on their exact origin. Only the public
	// GitHub release endpoint may hand off to its dedicated asset CDNs.
	return strings.EqualFold(base.Host, "github.com") && (u.Port() == "" || u.Port() == "443") &&
		(strings.EqualFold(u.Hostname(), "release-assets.githubusercontent.com") || strings.EqualFold(u.Hostname(), "objects.githubusercontent.com") || strings.EqualFold(u.Hostname(), "github-releases.githubusercontent.com"))
}

type payloadProgress struct {
	callback    func(DownloadProgress)
	total, prev int64
	last        time.Time
}

func (p *payloadProgress) report(done int64) {
	if p.callback == nil || done >= p.total {
		return
	}
	now := time.Now()
	dt := now.Sub(p.last)
	if !p.last.IsZero() && dt < 250*time.Millisecond {
		return
	}
	v := DownloadProgress{BytesTotal: p.total, BytesDone: done}
	if !p.last.IsZero() {
		v.Speed = int64(float64(done-p.prev) / dt.Seconds())
		if v.Speed > 0 {
			v.ETASec = float64(p.total-done) / float64(v.Speed)
		}
	}
	p.last, p.prev = now, done
	p.callback(v)
}

// Resume by copying a verified ordinary prefix into a fresh private file.
// No existing file is ever opened for writing, even if it is a hard link.
func downloadPart(ctx context.Context, client *http.Client, root *os.Root, raw, digest string, total int64, callback func(DownloadProgress)) (*os.File, string, error) {
	digest = strings.ToLower(digest)
	part := ".partial-" + digest
	f, tmp, err := payloadTemp(root)
	if err != nil {
		return nil, "", err
	}
	ready := false
	defer func() {
		if !ready {
			_ = f.Close()
			_ = root.Remove(tmp)
		}
	}()
	prior, statErr := root.Lstat(part)
	var offset int64
	if statErr == nil {
		if !prior.Mode().IsRegular() || prior.Size() <= 0 || prior.Size() >= total {
			return nil, "", errPayload
		}
		prev, e := payloadOpen(filepath.Join(root.Name(), part))
		if e != nil {
			return nil, "", e
		}
		st, e := prev.Stat()
		if e == nil && os.SameFile(st, prior) {
			offset, e = io.Copy(f, payloadReader{ctx, io.LimitReader(prev, prior.Size())})
		}
		_ = prev.Close()
		if e != nil || offset != prior.Size() {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", errPayload
		}
	} else if !os.IsNotExist(statErr) {
		return nil, "", statErr
	}
	for {
		report := payloadProgress{callback: callback, total: total}
		report.report(offset)
		err = receivePayload(ctx, client, f, raw, total, offset, &report, StallTimeout)
		if err == nil {
			sum, n, e := payloadHash(ctx, f)
			if e != nil {
				err = e
			} else if n != total || sum != digest {
				err = errPayload
			}
		}
		if err == nil {
			ready = true
			if st, e := root.Lstat(part); prior != nil && e == nil && os.SameFile(st, prior) {
				_ = root.Remove(part)
			}
			return f, tmp, nil
		}
		// A dropped connection may be resumed on the next invocation. A
		// bad range or a mismatched old prefix gets one clean full retry.
		if offset > 0 && ctx.Err() == nil && (errors.Is(err, errPayload) || errors.Is(err, errTransfer)) {
			if e := f.Truncate(0); e != nil {
				return nil, "", e
			}
			if _, e := f.Seek(0, io.SeekStart); e != nil {
				return nil, "", e
			}
			offset = 0
			continue
		}
		if st, e := f.Stat(); e == nil && st.Size() > offset && st.Size() < total && !errors.Is(err, errPayload) && f.Sync() == nil && payloadSingleLink(f) && f.Close() == nil {
			if prior == nil {
				_ = root.Link(tmp, part)
			} else if current, e := root.Lstat(part); e == nil && os.SameFile(prior, current) {
				_ = root.Rename(tmp, part)
			}
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", err
	}
}

func receivePayload(parent context.Context, client *http.Client, f *os.File, raw string, total, offset int64, progress *payloadProgress, stall time.Duration) (result error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	stalled := errors.New("更新下载停滞，请检查网络后重试")
	defer func() {
		if e := context.Cause(ctx); e != nil {
			result = e
		}
	}()
	watch := time.AfterFunc(stall, func() { cancel(stalled) })
	defer watch.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return errTransfer
	}
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	// #nosec G107 -- authenticated HTTPS release URL, redirects restricted above.
	resp, err := client.Do(req)
	if err != nil {
		return errTransfer
	}
	defer resp.Body.Close()
	if resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) > 1 || resp.Header.Get("Content-Encoding") != "" && !strings.EqualFold(resp.Header.Get("Content-Encoding"), "identity") {
		return errTransfer
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if len(resp.Header.Values("Content-Range")) != 0 {
			return errTransfer
		}
		if offset > 0 {
			if err = f.Truncate(0); err != nil {
				return err
			}
			if _, err = f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			offset = 0
		}
	case http.StatusPartialContent:
		if offset == 0 || len(resp.Header.Values("Content-Range")) != 1 || resp.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, total-1, total) {
			return errTransfer
		}
	default:
		return errTransfer
	}
	if resp.ContentLength >= 0 && resp.ContentLength != total-offset {
		return errPayload
	}
	src := io.LimitReader(resp.Body, total-offset+1)
	buf := make([]byte, 128<<10)
	done := offset
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, e := src.Read(buf)
		if n != 0 {
			if int64(n) > total-done {
				return errPayload
			}
			watch.Reset(stall)
			if _, err = f.Write(buf[:n]); err != nil {
				return err
			}
			done += int64(n)
			progress.report(done)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return errors.New("更新下载中断")
		}
	}
	if done != total {
		return io.ErrUnexpectedEOF
	}
	return ctx.Err()
}
