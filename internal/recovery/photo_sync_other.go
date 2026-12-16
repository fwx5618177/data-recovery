//go:build !darwin

package recovery

func syncStaged(s *stagedOutput) error { return s.tmp.Sync() }
func finishSync(_ []*pendingPhoto)     {}
