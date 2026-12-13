package netfs

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FindMountedRemoteImages only lists names of regular image files at the
// roots of already mounted network shares. It never opens image data or
// explores the network for additional servers or shares.
func FindMountedRemoteImages() []string {
	return imagesOnMounts(remoteMounts())
}

func imagesOnMounts(roots []string) []string {
	out := []string{}
	slices.Sort(roots)
	for _, root := range slices.Compact(roots) {
		if !filepath.IsAbs(root) || !displayPath(root) {
			continue
		}
		before, err := os.Lstat(root)
		if err != nil || !before.IsDir() || !ordinaryEntry(before) {
			continue
		}
		dir, err := os.Open(root)
		if err != nil {
			continue
		}
		if st, e := dir.Stat(); e == nil && os.SameFile(st, before) {
			out = listImages(out, dir)
		}
		_ = dir.Close()
	}
	slices.Sort(out)
	return out
}

func displayPath(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0
}

func listImages(out []string, dir *os.File) []string {
	for {
		entries, err := dir.ReadDir(256)
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !displayPath(entry.Name()) {
				continue
			}
			switch strings.ToLower(filepath.Ext(entry.Name())) {
			case ".img", ".dd", ".raw", ".iso", ".vhd", ".vhdx", ".dmg":
			default:
				continue
			}
			st, e := entry.Info()
			if e != nil || !st.Mode().IsRegular() || st.Size() <= 0 || !ordinaryEntry(st) {
				continue
			}
			out = append(out, filepath.Join(dir.Name(), entry.Name()))
		}
		if err != nil || len(entries) == 0 {
			return out
		}
	}
}
