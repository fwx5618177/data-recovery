//go:build !windows && !linux && !darwin

package netfs

func remoteMounts() []string { return nil }
