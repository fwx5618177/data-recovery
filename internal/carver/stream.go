package carver

import (
	"context"

	"data-recovery/internal/signature"
	"data-recovery/internal/types"
)

// Each worker owns the matcher for one chunk. The collector consumes the
// channels in disk order, even when later workers finish first. Both sides
// may read the chunk, but only the collector releases it after the close.
type chunk struct {
	Data    []byte
	Offset  int64
	matches chan []rawMatch
	release func()
}

type rawMatch struct {
	Offset    int64
	Signature *types.FileSignature
}

// Bound queued hits independently of media contents. A repeated two-byte
// signature must not allocate an entire match list or a header per hit.
func (e *Engine) matchChunk(ctx context.Context, c *chunk) {
	defer close(c.matches)
	if ctx.Err() != nil {
		return
	}
	const batchSize = 256
	var batch []rawMatch
	send := func() bool {
		select {
		case c.matches <- batch:
			batch = nil
			return true
		case <-ctx.Done():
			return false
		}
	}
	e.matcher.SearchStream(c.Data, c.Offset, func(m signature.Match) bool {
		if m.Offset-c.Offset >= e.config.ChunkSize {
			return true // next chunk owns overlap
		}
		if batch == nil {
			batch = make([]rawMatch, 0, batchSize)
		}
		batch = append(batch, rawMatch{m.Offset, m.Signature})
		return len(batch) < batchSize || send()
	})
	if len(batch) > 0 && ctx.Err() == nil {
		send()
	}
}

// PDF footers are observed during the same sweep as their headers. Keep
// only offsets, never a reference to an old chunk. A later incremental save
// can extend the document up to the next header or the configured size cap.
var pdfEndSignature types.FileSignature

const pdfEndMarker = "%%EOF"

func pdfHeaderAt(b []byte) bool {
	return len(b) >= 8 && b[4] == '-' && b[5] >= '0' && b[5] <= '9' && b[6] == '.' && b[7] >= '0' && b[7] <= '9'
}

type pdfStream struct {
	header rawMatch
	limit  int64
	end    int64
}

func (s *pdfStream) start(m rawMatch, maxSize, end int64) {
	if m.Signature.MaxSize > 0 {
		maxSize = min(maxSize, m.Signature.MaxSize)
	}
	*s = pdfStream{header: m, limit: m.Offset + min(maxSize, end-m.Offset)}
}

func (s *pdfStream) footer(c *chunk, offset int64) {
	end := offset + int64(len(pdfEndMarker))
	if s.header.Signature == nil || end > s.limit || offset < s.header.Offset+4 {
		return
	}
	// The overlap includes both bytes of a possible CRLF after the marker.
	tail := c.Data[end-c.Offset : min(int64(len(c.Data)), s.limit-c.Offset)]
	if len(tail) > 0 && (tail[0] == '\r' || tail[0] == '\n') {
		end++
		if tail[0] == '\r' && len(tail) > 1 && tail[1] == '\n' {
			end++
		}
	}
	s.end = end
}
