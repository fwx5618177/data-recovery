package updater

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const StallTimeout = 30 * time.Second

type DownloadProgress struct {
	BytesTotal int64   `json:"bytesTotal"`
	BytesDone  int64   `json:"bytesDone"`
	Speed      int64   `json:"speed"`
	ETASec     float64 `json:"etaSec"`
}

// DownloadAsset is the legacy digest-only API. It can never stage an update.
// New installations use Client.Stage with a signed manifest and pinned digest.
func DownloadAsset(ctx context.Context, asset Asset, dest string, progress func(DownloadProgress)) (string, error) {
	return downloadAsset(ctx, asset, dest, progress, StallTimeout)
}

func downloadAsset(ctx context.Context, asset Asset, dest string, progress func(DownloadProgress), stall time.Duration) (string, error) {
	u, e := url.Parse(asset.DownloadURL)
	if e != nil || u.User != nil || !releaseURL(asset.DownloadURL) && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) || asset.Size < 1 || asset.Size > maxPayloadBytes || !filepath.IsAbs(dest) || filepath.Clean(dest) != dest {
		return "", errPayload
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	dir, e := ensurePrivateDir(filepath.Dir(dest))
	if e != nil {
		return "", e
	}
	client := http.Client{CheckRedirect: payloadRedirect}
	report := payloadProgress{total: asset.Size, callback: progress}
	var digest string
	e = payloadCreate(ctx, filepath.Join(dir, filepath.Base(dest)), func(f *os.File) error {
		if err := receivePayload(ctx, &client, f, asset.DownloadURL, asset.Size, 0, &report, stall); err != nil {
			return err
		}
		sum, n, err := payloadHash(ctx, f)
		if err != nil {
			return err
		}
		if n != asset.Size {
			return errPayload
		}
		digest = sum
		return nil
	})
	if e != nil {
		return "", e
	}
	if progress != nil {
		progress(DownloadProgress{BytesTotal: asset.Size, BytesDone: asset.Size})
	}
	return digest, nil
}
