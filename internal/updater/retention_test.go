package updater

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func retentionOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// Three signed, non-executable text packages under a temporary configuration.
// Simulate successful commits without launching an installer or touching apps.
func stagedHistory(t *testing.T, preexisting bool) (*clientLab, []*Pending) {
	t.Helper()
	l := newClientLab(t, true)
	var rows []*Pending
	state := installation{}
	for i, v := range []string{"v1.1.0", "v1.2.0", "v1.3.0"} {
		l.source.Version = v
		l.source.Sequence++
		if i == 0 && preexisting {
			dir, err := PackageDir("cli", v)
			retentionOK(t, err)
			retentionOK(t, os.WriteFile(filepath.Join(dir, l.source.Assets[0].Name), l.payload, 0600))
		}
		p := l.stage()
		retentionOK(t, ClearPendingFor("cli"))
		retentionOK(t, state.record(*p, "installed"))
		rows = append(rows, p)
	}
	return l, rows
}

func TestRetentionOnlyDropsOwnedTwoGenerationsBack(t *testing.T) {
	l, rows := stagedHistory(t, false)
	backup := rows[0].BinaryPath + ".backup"
	retentionOK(t, os.WriteFile(backup, []byte("preserve"), 0600))
	for _, p := range rows[1:] {
		retentionOK(t, retireDownloadedPackage(p))
	}
	retentionOK(t, retireDownloadedPackage(rows[0]))
	if _, err := os.Lstat(rows[0].BinaryPath); !os.IsNotExist(err) {
		t.Fatal("owned obsolete package was not removed", err)
	}
	for _, p := range rows[1:] {
		data, err := os.ReadFile(p.BinaryPath)
		if err != nil || !bytes.Equal(data, l.payload) {
			t.Fatal("lost rollback or current package", err)
		}
	}
	data, err := os.ReadFile(backup)
	if err != nil || string(data) != "preserve" {
		t.Fatal("unrelated backup modified", err)
	}
}

func TestRetentionPreservesUntrustedOrActiveFiles(t *testing.T) {
	for _, reason := range []string{"preexisting", "pending", "failure", "active", "same-bytes-replacement", "altered", "hardlink", "bad-signature"} {
		t.Run(reason, func(t *testing.T) {
			l, rows := stagedHistory(t, reason == "preexisting")
			old := rows[0]
			want := l.payload
			switch reason {
			case "preexisting":
				if l.downloads != 2 {
					t.Fatal("expected a reused package")
				}
			case "pending":
				retentionOK(t, SavePending(*old))
			case "failure":
				state, err := getInstallation("cli")
				retentionOK(t, err)
				retentionOK(t, state.record(*old, "rollback-failed"))
			case "active":
				Version = old.Version
			case "same-bytes-replacement":
				st, err := os.Stat(old.BinaryPath)
				retentionOK(t, err)
				retentionOK(t, os.Rename(old.BinaryPath, old.BinaryPath+".old"))
				retentionOK(t, os.WriteFile(old.BinaryPath, l.payload, 0600))
				retentionOK(t, os.Chtimes(old.BinaryPath, st.ModTime(), st.ModTime()))
			case "altered":
				want = bytes.Repeat([]byte("x"), len(l.payload))
				retentionOK(t, os.WriteFile(old.BinaryPath, want, 0600))
			case "hardlink":
				retentionOK(t, os.Link(old.BinaryPath, old.BinaryPath+".other"))
			case "bad-signature":
				old.Signature = "changed"
			}
			_ = retireDownloadedPackage(old)
			got, err := os.ReadFile(old.BinaryPath)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatal("unexpected removal", err)
			}
		})
	}
}
