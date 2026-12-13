package netfs

import (
	"bufio"
	"io"
	"strings"
)

func networkType(fs string) bool {
	switch fs {
	case "smbfs", "smb3", "cifs", "nfs", "nfs4", "afpfs":
		return true
	}
	return false
}

func mappedDrives(mask uint32, isRemote func(string) bool) []string {
	var roots []string
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		path := string([]byte{'A' + byte(i), ':', '\\'})
		if isRemote(path) {
			roots = append(roots, path)
		}
	}
	return roots
}

func linuxShares(r io.Reader) []string {
	var roots []string
	s := bufio.NewScanner(r)
	for s.Scan() {
		before, after, ok := strings.Cut(s.Text(), " - ")
		fields := strings.Fields(before)
		fs, _, _ := strings.Cut(after, " ")
		if !ok || len(fields) < 6 || !networkType(fs) {
			continue
		}
		mount := strings.NewReplacer(`\040`, " ", `\134`, `\`).Replace(fields[4])
		if strings.HasPrefix(mount, "/mnt/") || strings.HasPrefix(mount, "/media/") {
			roots = append(roots, mount)
		}
	}
	return roots
}
