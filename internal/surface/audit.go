package surface

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"time"
)

// AuditLog replays the ordered block stream without reading the source. A
// continuation starts at a validated checkpoint. Its earlier log belongs to
// the previous batch. Return the hash of the exact expected anomalies stream.
func (r *Result) AuditLog(ctx context.Context, input io.Reader, prior *Result) (string, error) {
	invalid := errors.New("读测日志与结果不符")
	if r.Validate() != nil {
		return "", invalid
	}
	got := Result{Options: r.Options, Planned: r.Planned}
	if prior != nil {
		old, current := prior.Options, r.Options
		old.ResumeFrom, current.ResumeFrom = "", ""
		if prior.Validate() != nil || prior.Pass != r.Pass || prior.Source != r.Source || prior.Fingerprint != r.Fingerprint ||
			prior.Status != "cancelled" || old != current || prior.Size != 0 && (prior.Planned != r.Planned || prior.Size != r.Size || prior.Sector != r.Sector) ||
			prior.Attempted > r.Attempted || len(prior.Retests) > len(r.Retests) || !slices.Equal(prior.Retests, r.Retests[:len(prior.Retests)]) {
			return "", invalid
		}
		got.Read, got.Attempted, got.Errors, got.Blocks = prior.Read, prior.Attempted, prior.Errors, prior.Blocks
		got.Duration, got.Bins = prior.Duration, prior.Bins
		got.Segments, got.Map, got.Alerts = slices.Clone(prior.Segments), slices.Clone(prior.Map), slices.Clone(prior.Alerts)
	}
	anomalies := sha256.New()
	block := r.Options.BlockBytes
	perSegment := (r.Planned-1)/block/48 + 1
	reader := bufio.NewReaderSize(input, 64<<10)
	var canonical bytes.Buffer
	enc := json.NewEncoder(&canonical)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		var a Anomaly
		if err != nil || got.Blocks >= r.Blocks || json.Unmarshal(line, &a) != nil {
			return "", invalid
		}
		canonical.Reset()
		if enc.Encode(a) != nil || !bytes.Equal(line, canonical.Bytes()) {
			return "", invalid
		}
		off := got.Attempted
		if r.Options.Mode == "random" {
			off = randomIndex(got.Blocks, r.Planned/block) * block
		}
		if a.Offset != off || a.Requested != min(block, r.Planned-got.Attempted) || a.ReadBytes < 0 || a.ReadBytes > a.Requested ||
			a.Error == "" && a.ReadBytes != a.Requested || a.Latency < 0 || a.Latency > r.Duration-got.Duration {
			return "", invalid
		}
		if got.Blocks%perSegment == 0 {
			got.Segments = append(got.Segments, Segment{Offset: got.Attempted})
		}
		if len(got.Segments) == 0 {
			return "", invalid
		}
		seg := &got.Segments[len(got.Segments)-1]
		seg.ReadBytes += a.ReadBytes
		seg.Duration += a.Latency
		got.Read += a.ReadBytes
		got.Attempted += a.Requested
		got.Duration += a.Latency
		got.Blocks++
		if a.Error != "" {
			got.Errors++
		} else {
			got.Bins[bin(a.Latency)]++
		}
		got.mapBlock(a)
		if a.Error != "" || a.Latency >= time.Second {
			anomalies.Write(line)
		}
	}
	if r.Read != got.Read || r.Attempted != got.Attempted || r.Blocks != got.Blocks || r.Errors != got.Errors ||
		r.Duration != got.Duration || r.Bins != got.Bins || !slices.Equal(r.Map, got.Map) || !slices.Equal(r.Alerts, got.Alerts) ||
		!slices.Equal(r.Segments, got.Segments) || !r.validRetestEvidence() {
		return "", invalid
	}
	return hex.EncodeToString(anomalies.Sum(nil)), nil
}

// The separate sub-block retests exist only in the result, never in the main
// log. Verify their relationship to alerts without claiming independent timing.
func (r *Result) validRetestEvidence() bool {
	if r.Options.Mode != "deep" || r.Attempted < r.Planned {
		return len(r.Retests) == 0
	}
	step := min(r.Options.BlockBytes, max(int64(r.Sector), 64<<10))
	i := 0
	for _, alert := range r.Alerts {
		for off, end := alert.Offset, alert.Offset+alert.Requested; off < end && i < 512; {
			if i == len(r.Retests) {
				return r.Status == "failed" || r.Status == "cancelled"
			}
			a := r.Retests[i]
			if a.Offset != off || a.Requested != min(end-off, step) {
				return false
			}
			i++
			if a.Error != "" {
				return i == len(r.Retests) && (r.Status == "failed" || r.Status == "cancelled")
			}
			if a.ReadBytes != a.Requested {
				return false
			}
			off += a.Requested
		}
	}
	return i == len(r.Retests)
}
