package updater

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
)

// Keep damaged cache bytes for diagnosis without blocking a clean retry.
// Called only with fresh, signed metadata while holding the client lock.
// Unknown files, links, active packages and rollback caches are left alone.
func quarantineDownload(p Pending) {
	state, e := getInstallation(p.Product)
	if e != nil {
		return
	}
	for _, record := range []*Pending{state.Current, state.Previous} {
		if record != nil && record.BinaryPath == p.BinaryPath {
			return
		}
	}
	f, e := OpenPackage(p)
	if e != nil {
		return
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return
	}
	hash, n, e := payloadHash(context.Background(), f)
	if e != nil || hash == p.SHA256 && n == p.SizeBytes {
		return
	}
	root, e := payloadDirectory(filepath.Dir(p.BinaryPath))
	if e != nil {
		return
	}
	defer root.Close()
	here, e := root.Lstat(p.AssetName)
	if e != nil || !os.SameFile(here, before) || !payloadSingleLink(f) {
		return
	}
	if e = f.Close(); e != nil {
		return
	}
	dir := ".damaged-" + rand.Text()
	if root.Mkdir(dir, 0700) != nil {
		return
	}
	if root.Rename(p.AssetName, filepath.Join(dir, p.AssetName)) == nil {
		auditLog("isolated_corrupt_download", "product", p.Product, "version", p.Version)
	}
}
