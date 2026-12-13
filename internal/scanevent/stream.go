package scanevent

import (
	"sync"
	"time"

	"data-recovery/internal/types"
)

// Stream serializes batches for one scan. The same consumer handles every
// batch, even when the queue fills. A flush waits for all prior deliveries.
type Stream struct {
	mu      sync.Mutex
	batcher *FileFoundBatcher
	timer   *time.Timer
	queue   chan delivery
	done    chan struct{}
	err     error // accessed by consumer until done closes
	closed  bool
}

type delivery struct {
	files []*types.RecoveredFile
	ack   chan error
}

func NewStream(consume func([]*types.RecoveredFile) error) *Stream {
	s := &Stream{queue: make(chan delivery, 64), done: make(chan struct{})}
	s.batcher = NewFileFoundBatcher(func(files []*types.RecoveredFile) { s.queue <- delivery{files: files} })
	go func() {
		defer close(s.done)
		for d := range s.queue {
			if d.ack != nil {
				d.ack <- s.err
				continue
			}
			// Continue sending UI events after a persistence failure, but prevent
			// a later successful append from advancing the failed checkpoint.
			if err := consume(d.files); err != nil && s.err == nil {
				s.err = err
			}
		}
	}()
	return s
}

func (s *Stream) Add(f *types.RecoveredFile) {
	if f == nil {
		return
	}
	// The engine may update validation fields as soon as this callback returns.
	file := *f
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.batcher.Add(&file)
		// A slow scan may find one file and then go quiet for minutes.
		// Flush even when no further call to Add arrives.
		if s.timer == nil {
			s.timer = time.AfterFunc(BatchInterval, func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				if !s.closed {
					s.batcher.Flush()
				}
				s.timer = nil
			})
		}
	}
}

func (s *Stream) Flush() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		<-s.done
		return s.err
	}
	s.batcher.Flush()
	ack := make(chan error, 1)
	s.queue <- delivery{ack: ack}
	s.mu.Unlock()
	return <-ack
}

func (s *Stream) Close() error {
	s.mu.Lock()
	if !s.closed {
		if s.timer != nil {
			s.timer.Stop()
		}
		s.batcher.Flush()
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	<-s.done
	return s.err
}
