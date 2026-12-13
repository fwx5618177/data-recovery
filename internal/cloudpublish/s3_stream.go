package cloudpublish

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"

	"data-recovery/internal/storageplan"
)

// Each range has its own request timeout. A single, strong ETag and a final
// full-object SHA-256 prevent returning a mixture of different versions.
func readRanges(ctx context.Context, c *http.Client, endpoint string, auth authorization, p storageplan.Part, dst io.Writer, step int64) (bool, error) {
	var etag string
	h := sha256.New()
	out := io.MultiWriter(dst, h)
	for start := int64(0); start < p.Bytes; start += step {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		last := min(start+step, p.Bytes) - 1
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return false, errRemote
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, last))
		if etag != "" {
			req.Header.Set("If-Match", etag)
		}
		req.Header.Set("Accept-Encoding", "identity")
		req.Header.Set("Cache-Control", "no-cache, no-store")
		if err = auth.apply(req, ""); err != nil {
			return false, err
		}
		resp, err := c.Do(req)
		if err != nil {
			return false, errRemote
		}
		if start == 0 && resp.StatusCode == http.StatusNotFound {
			_ = resp.Body.Close()
			return false, nil
		}
		if start == 0 {
			etag = resp.Header.Get("ETag")
		}
		expected := fmt.Sprintf("bytes %d-%d/%d", start, last, p.Bytes)
		if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Range") != expected ||
			!validETag.MatchString(etag) || resp.Header.Get("ETag") != etag {
			_ = resp.Body.Close()
			return false, errConflict
		}
		err = copyExact(resp, out, last-start+1)
		_ = resp.Body.Close()
		if err != nil {
			return false, err
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return false, errConflict
	}
	return true, nil
}

func uploadMultipart(ctx context.Context, c *http.Client, auth authorization, j *uploadJournal, p storageplan.Part, step int64) (string, error) {
	id, err := j.load(p.Number)
	if err != nil {
		return "blocked", err
	}
	found, err := verifyRemote(ctx, c, auth.endpoint, auth, p)
	if err != nil {
		return "blocked", err
	}
	if found {
		return "already_verified", nil
	}
	f, err := openPart(ctx, p)
	if err != nil {
		return "blocked", err
	}
	defer f.Close()
	m := multipartClient{ctx: ctx, client: c, auth: auth}
	if err = m.transfer(j, id, f, p, step); err != nil {
		return "unverified", err
	}
	found, err = verifyRemote(ctx, c, auth.endpoint, auth, p)
	if err != nil {
		return "unverified", err
	}
	if !found {
		return "unverified", errPut
	}
	return "verified", nil
}

// Build a compact index of segment digests while hashing the entire approved
// ciphertext. Only the current segment needs block-level hashes in memory.
func segmentIndex(ctx context.Context, src io.ReaderAt, p storageplan.Part, step int64) ([]uploadedSegment, error) {
	if step < 5<<20 || step > 5<<30 || p.Bytes < 1 || p.Bytes > 10000*step {
		return nil, errS3Size
	}
	whole := sha256.New()
	buf := make([]byte, min(p.Bytes, 4<<20))
	var parts []uploadedSegment
	for start := int64(0); start < p.Bytes; start += step {
		hash := sha256.New()
		end := min(start+step, p.Bytes)
		for off := start; off < end; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			chunk := buf[:min(int64(len(buf)), end-off)]
			n, err := src.ReadAt(chunk, off)
			if err != nil || n != len(chunk) {
				return nil, errArchive
			}
			_, _ = whole.Write(chunk)
			_, _ = hash.Write(chunk)
			off += int64(n)
		}
		parts = append(parts, uploadedSegment{Number: len(parts) + 1, ChecksumSHA256: base64.StdEncoding.EncodeToString(hash.Sum(nil))})
	}
	if hex.EncodeToString(whole.Sum(nil)) != p.SHA256 {
		return nil, errArchive
	}
	return parts, nil
}

type segmentFile struct{ *io.SectionReader }

func (segmentFile) Close() error { return nil }

func (m multipartClient) transfer(j *uploadJournal, id string, src io.ReaderAt, p storageplan.Part, step int64) error {
	parts, err := segmentIndex(m.ctx, src, p, step)
	if err != nil {
		return err
	}
	if id == "" {
		if !j.valid() {
			return errState
		}
		id, err = m.initiate()
		if err != nil {
			return err
		}
		// Persist even if cancellation arrives immediately after initiation.
		if err = j.save(p.Number, id); err != nil {
			return err
		}
	} else if err = m.resume(id, parts, p.Bytes, step); err != nil {
		return err
	}
	for i, part := range parts {
		if part.ETag != "" {
			continue
		}
		if !j.valid() {
			return errState
		}
		start := int64(i) * step
		length := min(step, p.Bytes-start)
		hash, _ := base64.StdEncoding.DecodeString(part.ChecksumSHA256)
		digest := hex.EncodeToString(hash)
		checked := &checkedBody{ctx: m.ctx, file: segmentFile{io.NewSectionReader(src, start, length)}, remaining: length, buffer: make([]byte, min(length, 4<<20))}
		if !checked.pin(digest) {
			return errArchive
		}
		if err = m.send(id, &parts[i], checked, length, digest); err != nil {
			return err
		}
	}
	if !j.valid() {
		return errState
	}
	return m.complete(id, parts)
}
