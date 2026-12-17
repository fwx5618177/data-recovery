//go:build !darwin

package appcore

func readOnlyMacVolume(string) bool { return false }
