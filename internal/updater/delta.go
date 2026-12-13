package updater

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

// Delta is optional. The caller obtains its digest from the same signed
// manifest as the full release. A patch never grants a new target digest.
type Delta struct {
	URL        string `json:"url"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"sizeBytes"`
	BaseSHA256 string `json:"baseSHA256"`
}

const (
	deltaMagic    = "DRDELTA1"
	minDeltaChunk = 8 << 10
	maxDeltaChunk = 64 << 10
	deltaLiteral  = 1
	deltaCopy     = 2
)

var errDelta = errors.New("差分文件损坏或与基包和目标版本不一致")

type deltaHeader struct {
	Magic  [8]byte
	Base   [32]byte
	Target [32]byte
	Size   uint64
}

// Content-defined boundaries recover useful matches after insertions and
// deletions. Only SHA-256 fingerprints and offsets are kept for the base.
func deltaChunks(ctx context.Context, f *os.File, visit func([32]byte, int64, []byte) error) ([32]byte, error) {
	r := bufio.NewReaderSize(payloadReader{ctx, io.NewSectionReader(f, 0, maxPayloadBytes+1)}, maxDeltaChunk)
	h := sha256.New()
	var sum [32]byte
	var offset int64
	for {
		buf, err := r.Peek(maxDeltaChunk)
		if err != nil && err != io.EOF {
			return sum, err
		}
		if len(buf) == 0 {
			break
		}
		var rolling uint64
		for i := minDeltaChunk - 1; i < len(buf); i++ {
			rolling = (rolling << 1) + uint64(buf[i])*0x9e3779b185ebca87
			if rolling&0x3fff == 0x268d {
				buf = buf[:i+1]
				break
			}
		}
		if offset+int64(len(buf)) > maxPayloadBytes {
			return sum, errPayload
		}
		if err = visit(sha256.Sum256(buf), offset, buf); err != nil {
			return sum, err
		}
		_, _ = h.Write(buf)
		if _, err = r.Discard(len(buf)); err != nil {
			return sum, err
		}
		offset += int64(len(buf))
	}
	if offset == 0 {
		return sum, errPayload
	}
	copy(sum[:], h.Sum(nil))
	return sum, nil
}

// GenerateDelta creates a deterministic patch in a new file. All arguments
// are absolute local paths. Publication and signing remain separate actions.
func GenerateDelta(ctx context.Context, base, target, out string) (Delta, error) {
	if err := ctx.Err(); err != nil {
		return Delta{}, err
	}
	old, err := payloadOpen(base)
	if err != nil {
		return Delta{}, err
	}
	defer old.Close()
	next, err := payloadOpen(target)
	if err != nil {
		return Delta{}, err
	}
	defer next.Close()
	index := make(map[[32]byte]int64)
	sum, err := deltaChunks(ctx, old, func(key [32]byte, offset int64, _ []byte) error {
		index[key] = offset
		return nil
	})
	if err != nil {
		return Delta{}, err
	}
	digest, size, err := payloadHash(ctx, next)
	if err != nil {
		return Delta{}, err
	}
	header := deltaHeader{Magic: [8]byte([]byte(deltaMagic)), Base: sum, Size: uint64(size)}
	_, _ = hex.Decode(header.Target[:], []byte(digest))
	d := Delta{BaseSHA256: hex.EncodeToString(sum[:])}
	err = payloadCreate(ctx, out, func(f *os.File) error {
		if e := binary.Write(f, binary.LittleEndian, &header); e != nil {
			return e
		}
		w := gzip.NewWriter(f)
		written, e := deltaChunks(ctx, next, func(key [32]byte, _ int64, b []byte) error {
			var rec [9]byte
			binary.LittleEndian.PutUint32(rec[1:5], uint32(len(b)))
			if pos, ok := index[key]; ok {
				rec[0] = deltaCopy
				binary.LittleEndian.PutUint32(rec[5:], uint32(pos))
				_, e := w.Write(rec[:])
				return e
			}
			rec[0] = deltaLiteral
			if _, e := w.Write(rec[:5]); e != nil {
				return e
			}
			_, e := w.Write(b)
			return e
		})
		if e != nil {
			return e
		}
		if e = w.Close(); e != nil {
			return e
		}
		if written != header.Target {
			return errDelta
		}
		d.SHA256, d.SizeBytes, e = payloadHash(ctx, f)
		return e
	})
	if err != nil {
		return Delta{}, err
	}
	return d, nil
}

// ApplyDelta requires the target size and SHA-256 from an independent source.
// The base and patch are never modified, and out must not already exist.
func ApplyDelta(ctx context.Context, base, patch, out string, size int64, sha256 string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !validPayload(size, sha256) {
		return errPayload
	}
	old, err := payloadOpen(base)
	if err != nil {
		return err
	}
	defer old.Close()
	diff, err := payloadOpen(patch)
	if err != nil {
		return err
	}
	defer diff.Close()
	return payloadCreate(ctx, out, func(f *os.File) error {
		return applyPatch(ctx, old, diff, f, "", size, sha256)
	})
}

func applyPatch(ctx context.Context, base, patch *os.File, out io.Writer, wantBase string, size int64, digest string) error {
	src := bufio.NewReader(payloadReader{ctx, io.NewSectionReader(patch, 0, maxPayloadBytes+1)})
	var header deltaHeader
	if binary.Read(src, binary.LittleEndian, &header) != nil || string(header.Magic[:]) != deltaMagic || header.Size != uint64(size) || !strings.EqualFold(hex.EncodeToString(header.Target[:]), digest) {
		return errDelta
	}
	bhash, bs, err := payloadHash(ctx, base)
	if err != nil {
		return err
	}
	if bhash != hex.EncodeToString(header.Base[:]) || wantBase != "" && !strings.EqualFold(bhash, wantBase) {
		return errDelta
	}
	r, err := gzip.NewReader(src)
	if err != nil {
		return errDelta
	}
	defer r.Close()
	r.Multistream(false)
	h := sha256.New()
	dst := io.MultiWriter(out, h)
	buf := make([]byte, maxDeltaChunk)
	for remain := size; remain > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		var rec [5]byte
		if _, err = io.ReadFull(r, rec[:]); err != nil {
			return errDelta
		}
		n := int64(binary.LittleEndian.Uint32(rec[1:]))
		if n < 1 || n > maxDeltaChunk || n > remain || n < minDeltaChunk && n != remain {
			return errDelta
		}
		switch rec[0] {
		case deltaLiteral:
			if _, err = io.ReadFull(r, buf[:n]); err != nil {
				return errDelta
			}
		case deltaCopy:
			var pos uint32
			if binary.Read(r, binary.LittleEndian, &pos) != nil || int64(pos)+n > bs {
				return errDelta
			}
			if _, err = base.ReadAt(buf[:n], int64(pos)); err != nil {
				return errDelta
			}
		default:
			return errDelta
		}
		if _, err = dst.Write(buf[:n]); err != nil {
			return err
		}
		remain -= n
	}
	if _, err = io.ReadFull(r, buf[:1]); err != io.EOF {
		return errDelta
	}
	if _, err = src.ReadByte(); err != io.EOF || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), digest) {
		return errDelta
	}
	return nil
}
