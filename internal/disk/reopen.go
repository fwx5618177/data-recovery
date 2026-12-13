package disk

import (
	"fmt"
	"os"
	"time"
)

type reopenableReader interface {
	DiskReader
	Reopen() (DiskReader, error)
}

// The source of a scan is its logical address space (including decryption
// and RAID layout), before adding timeouts and unreadable-sector zero fill.
func logicalReader(src DiskReader) DiskReader {
	switch r := src.(type) {
	case *ResilientReader:
		return logicalReader(r.underlying)
	case *TimeoutReader:
		return logicalReader(r.underlying)
	default:
		return src
	}
}

// IdentityReader is a bounded, non-zero-filling view for identity sampling.
// Borrowed readers without a reopen factory keep their original handle.
func IdentityReader(src DiskReader) DiskReader {
	r, ok := logicalReader(src).(reopenableReader)
	if !ok {
		return nil
	}
	return NewTimeoutReader(r, 0)
}

// OpenImageInfo returns the open image's identity, never a fresh stat of the
// display path. A file may have been moved while the original was still open.
func OpenImageInfo(src DiskReader) (os.FileInfo, error) {
	r, ok := logicalReader(src).(*imageFileReader)
	if !ok {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.file == nil {
		return nil, fmt.Errorf("镜像未打开: %w", os.ErrClosed)
	}
	return r.file.Stat()
}

// OpenFresh recreates the logical address space for recovery or preview. Scans
// may already have closed / cancelled their handles. Never carry over a scan's
// zero-filling ResilientReader when delivering bytes to the user.
func OpenFresh(src DiskReader) (DiskReader, error) {
	src = logicalReader(src)
	if r, ok := src.(reopenableReader); ok {
		return r.Reopen()
	}
	return borrowedReader{src}, nil
}

type borrowedReader struct{ DiskReader }

func (borrowedReader) Close() error { return nil }

func reopenPath(path string) (DiskReader, error) {
	reader := NewReader(path)
	if err := OpenWithTimeout(reader, 5*time.Second); err != nil {
		return nil, err
	}
	return reader, nil
}

// SourcePaths lists all backing devices for the destination safety check.
func SourcePaths(src DiskReader) []string {
	src = logicalReader(src)
	if r, ok := src.(interface{ SourcePaths() []string }); ok {
		return r.SourcePaths()
	}
	return []string{src.DevicePath()}
}
