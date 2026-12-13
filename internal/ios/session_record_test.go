package ios

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRecognizeDeviceBackupDirectory(t *testing.T) {
	if !looksLikeUDID("00008101-001ABCDE01234567") || looksLikeUDID("00008101-001ABCDE0123456Z") {
		t.Fatal("expected 8-16 hexadecimal device identifier")
	}
}

func TestSessionRefusesUnparsedEncryptedContents(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "ab"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ab", "ab01"), bytes.Repeat([]byte{4}, 16), 0600); err != nil {
		t.Fatal(err)
	}
	session := &Session{Backup: &Backup{Root: dir, IsEncrypted: true}, classKeys: map[uint32][]byte{}}
	var got bytes.Buffer
	err := session.WriteFile(FileRecord{Flags: 1, FileID: "ab01"}, &got)
	if err == nil || got.Len() != 0 {
		t.Fatalf("published ciphertext with no file key: %v", err)
	}
}

func TestExtractDirectFileAttributes(t *testing.T) {
	wrapped := bytes.Repeat([]byte{9}, 44)
	root := &Value{Kind: KindDict, Dict: map[string]*Value{
		"$objects": {Kind: KindArray, Array: []*Value{
			{Kind: KindString, String: "$null"},
			{Kind: KindDict, Dict: map[string]*Value{
				"Size":            {Kind: KindInt, Int: 24},
				"ProtectionClass": {Kind: KindInt, Int: 3},
				"EncryptionKey":   {Kind: KindUID, UID: 2},
			}},
			{Kind: KindDict, Dict: map[string]*Value{"NS.data": {Kind: KindData, Data: wrapped}}},
		}},
		"$top": {Kind: KindDict, Dict: map[string]*Value{"root": {Kind: KindUID, UID: 1}}},
	}}
	data, err := EncodePlist(root)
	if err != nil {
		t.Fatal(err)
	}
	var rec FileRecord
	extractFileAttrs(data, &rec)
	if rec.Size != 24 || rec.ProtectionClass != 3 || !bytes.Equal(rec.EncryptionKey, wrapped) {
		t.Fatal("missing direct MBFile properties")
	}
}
