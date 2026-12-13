package updater

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

const auditMaxSize int64 = 1 << 20

// Hosts and the independent installer share a bounded JSONL journal. Never
// open the previous path for writing, even if a local link is substituted.
func auditLog(event string, kvPairs ...string) {
	path, e := AuditLogPath()
	if e != nil {
		return
	}
	dir := filepath.Dir(path)
	unlock, e := lockInDirectory(dir, "update-audit.lock")
	if e != nil {
		return
	}
	defer unlock()
	root, e := payloadDirectory(dir)
	if e != nil {
		return
	}
	defer root.Close()
	var history []byte
	if f, err := payloadOpen(path); err == nil {
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return
		}
		start := max(st.Size()-auditMaxSize/2, 0)
		history, err = io.ReadAll(io.NewSectionReader(f, start, auditMaxSize))
		_ = f.Close()
		if err != nil {
			return
		}
		if start > 0 {
			_, history, _ = bytes.Cut(history, []byte("\n"))
		}
	} else if !os.IsNotExist(err) {
		return
	}
	entry := map[string]string{"event": event, "time": time.Now().UTC().Format(time.RFC3339Nano)}
	for i := 0; i+1 < len(kvPairs); i += 2 {
		entry[kvPairs[i]] = kvPairs[i+1]
	}
	line, e := json.Marshal(entry)
	if e != nil || int64(len(line)) >= auditMaxSize/2 {
		return
	}
	name := ".update-audit-" + rand.Text()
	f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return
	}
	defer func() { _ = root.Remove(name) }()
	_, e = f.Write(append(append(history, line...), '\n'))
	if f.Close() != nil || e != nil {
		return
	}
	_ = root.Rename(name, filepath.Base(path))
}

func AuditLogPath() (string, error) {
	base, e := configDir()
	if e != nil {
		return "", e
	}
	dir, e := ensurePrivateDir(filepath.Join(base, "data-recovery"))
	if e != nil {
		return "", e
	}
	return filepath.Join(dir, "update_audit.log"), nil
}
