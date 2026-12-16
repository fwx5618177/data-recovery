package recovery

import (
	"errors"
	"syscall"
)

// Flush each file to the device first. A full device-cache barrier follows
// all successful fsyncs on the same volume before any name becomes public.
func syncStaged(s *stagedOutput) error {
	for {
		err := syscall.Fsync(int(s.tmp.Fd()))
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return s.tmp.Sync()
		}
		return nil
	}
}

func finishSync(batch []pendingPhoto) {
	flushed := make(map[int32]error)
	for i := range batch {
		p := &batch[i]
		if p.syncErr != nil {
			continue
		}
		st, ok := p.stage.stat.Sys().(*syscall.Stat_t)
		if !ok {
			p.syncErr = p.stage.tmp.Sync()
			continue
		}
		err, done := flushed[st.Dev]
		if !done {
			err = p.stage.tmp.Sync()
			flushed[st.Dev] = err
		}
		p.syncErr = err
	}
}
