package disk

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

// TimeoutReader bounds the caller's wait even when the OS cannot interrupt
// a read. Timed-out requests keep ownership of their scratch buffer and slot
// until the underlying ReadAt returns.
type TimeoutReader struct {
	underlying DiskReader
	timeout    time.Duration
	slots      chan struct{}
	buffers    sync.Pool
	cancelOnce sync.Once
	stopped    chan struct{}
}

const maxPendingReads = 8

func NewTimeoutReader(underlying DiskReader, timeout time.Duration) *TimeoutReader {
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	return &TimeoutReader{
		underlying: underlying, timeout: timeout, slots: make(chan struct{}, maxPendingReads),
		buffers: sync.Pool{New: func() any { return new([]byte) }},
		stopped: make(chan struct{}),
	}
}

func (r *TimeoutReader) Open() error          { return r.underlying.Open() }
func (r *TimeoutReader) Close() error         { return r.underlying.Close() }
func (r *TimeoutReader) Size() (int64, error) { return r.underlying.Size() }
func (r *TimeoutReader) SectorSize() int      { return r.underlying.SectorSize() }
func (r *TimeoutReader) DevicePath() string   { return r.underlying.DevicePath() }

type readResult struct {
	n   int
	err error
}

func (r *TimeoutReader) ReadAt(buf []byte, offset int64) (int, error) {
	select {
	case <-r.stopped:
		return 0, ErrReaderCancelled
	default:
	}
	if len(buf) == 0 {
		return 0, nil
	}
	timer := time.NewTimer(r.timeout)
	defer timer.Stop()
	select {
	case r.slots <- struct{}{}:
	case <-r.stopped:
		return 0, ErrReaderCancelled
	case <-timer.C:
		return 0, errReadQueueStalled
	}
	// Only this routine may copy into buf. The worker never retains a caller's
	// slice, even if it returns after cancellation or after the next read starts.
	size := len(buf)
	work := r.buffers.Get().(*[]byte)
	if cap(*work) < size {
		*work = make([]byte, size)
	}
	done := make(chan readResult)
	abandoned := make(chan struct{})
	defer close(abandoned)
	go func() {
		defer func() { <-r.slots }()
		n, err := r.underlying.ReadAt((*work)[:size], offset)
		select {
		case done <- readResult{n, err}: // owner transfers back to caller
		case <-abandoned:
			r.buffers.Put(work)
		}
	}()
	select {
	case res := <-done:
		defer r.buffers.Put(work)
		if res.n < 0 || res.n > size {
			return 0, fmt.Errorf("读取器返回无效长度 %d", res.n)
		}
		copy(buf, (*work)[:res.n])
		return res.n, res.err
	case <-timer.C:
		return 0, fmt.Errorf("ReadAt(offset=%d, size=%d) 超时 %v: %w", offset, size, r.timeout, errTimeoutIO)
	case <-r.stopped:
		return 0, ErrReaderCancelled
	}
}

func (r *TimeoutReader) Cancel() error {
	var err error
	r.cancelOnce.Do(func() {
		close(r.stopped)
		if c, ok := r.underlying.(Canceller); ok {
			err = c.Cancel()
		}
	})
	return err
}

var errTimeoutIO = errors.New("disk read timeout")
var errReadQueueStalled = errors.New("磁盘读取队列持续阻塞")

var _ DiskReader = (*TimeoutReader)(nil)
var _ Canceller = (*TimeoutReader)(nil)
