package netfs

import (
	"os"
)

func remoteMounts() []string {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil
	}
	defer f.Close()
	return linuxShares(f)
}
