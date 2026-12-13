package updater

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// The receipt is scoped to this exact download on this filesystem. A valid
// release signature alone is not authority to delete an existing user copy.
func downloadReceipt(p Pending, f *os.File) (name, digest string, err error) {
	id, err := downloadIdentity(f)
	if err != nil {
		return "", "", err
	}
	key := fmt.Sprintf("%s/%s/%s/%s/%s", p.Product, p.Version, p.Channel, p.OS, p.Arch)
	name = fmt.Sprintf("owned-%x.json", sha256.Sum256([]byte(key)))
	body := fmt.Sprintf("download/v1/%s/%s/%s/%d/%s", key, p.AssetName, p.SHA256, p.SizeBytes, id)
	return name, fmt.Sprintf("%x", sha256.Sum256([]byte(body))), nil
}

// Called only after a newly fetched package passes VerifyPending. Reusing
// an existing file must never grant ownership, even for identical bytes.
func markDownloadedPackage(p Pending) error {
	f, err := OpenPackage(p)
	if err != nil {
		return err
	}
	defer f.Close()
	name, digest, err := downloadReceipt(p, f)
	if err != nil {
		return err
	}
	dir, err := PendingDirFor(p.Product)
	if err != nil {
		return err
	}
	return payloadCreate(context.Background(), filepath.Join(dir, name), func(dst *os.File) error {
		return json.NewEncoder(dst).Encode(digest)
	})
}

// The installer passes only the entry evicted from installation.Previous
// after committing a successful installation, under both installation and
// client locks. Never scan version directories or remove backup workspaces.
func retireDownloadedPackage(p *Pending) error {
	if p == nil || p.Version == Version {
		return nil
	}
	state, err := getInstallation(p.Product)
	if err != nil {
		return err
	}
	if state.Last.Status != "installed" || state.Current == nil || state.Previous == nil ||
		state.Last.Version != state.Current.Version || p.Version == state.Last.PreviousVersion {
		return nil
	}
	for _, saved := range []*Pending{state.Current, state.Previous} {
		// A downgrade never discards a newer package needed for recovery.
		if cmp, e := CompareRelease(p.Version, saved.Version); e != nil || cmp >= 0 || saved.BasePath == p.BinaryPath {
			return nil
		}
	}
	pending, err := LoadPendingFor(p.Product)
	if err != nil {
		return err
	}
	if pending != nil && (pending.Version == p.Version || pending.BasePath == p.BinaryPath) {
		return nil
	}
	f, err := OpenPackage(*p)
	if err != nil {
		return err
	}
	defer f.Close()
	name, want, err := downloadReceipt(*p, f)
	if err != nil {
		return err
	}
	var receipt string
	if err = readRecord(p.Product, name, &receipt); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if receipt != want {
		return errUnsafePath
	}
	if err = verifySavedPackage(*p); err != nil {
		return err
	}
	// Pin the verified directory and compare the opened object once more
	// after the full hash pass. Never unlink a public cache name by itself.
	root, err := payloadDirectory(filepath.Dir(p.BinaryPath))
	if err != nil {
		return err
	}
	defer root.Close()
	before, err := f.Stat()
	if err != nil {
		return err
	}
	here, err := root.Lstat(p.AssetName)
	if err != nil || !os.SameFile(before, here) || !payloadSingleLink(f) {
		return errUnsafePath
	}
	if _, after, e := downloadReceipt(*p, f); e != nil || after != want {
		return errUnsafePath
	}
	quarantine := ".retiring-" + rand.Text()
	if err = payloadUnused(root, quarantine); err != nil {
		return err
	}
	if err = root.Rename(p.AssetName, quarantine); err != nil {
		return err
	}
	moved, err := root.Lstat(quarantine)
	if err != nil || !os.SameFile(before, moved) || !payloadSingleLink(f) || moved.Size() != before.Size() || !moved.ModTime().Equal(before.ModTime()) {
		// Preserve a concurrent replacement; never remove it or overwrite
		// anything that subsequently appeared under the original name.
		return fmt.Errorf("%w: retained %s", errUnsafePath, quarantine)
	}
	if err = root.Remove(quarantine); err != nil {
		return err
	}
	auditLog("cache_retired", "product", p.Product, "version", p.Version)
	return nil
}
