package forensics

import (
	"bytes"
	"io"
	"os"
	"testing"
)

func TestExternalSignerInput(t *testing.T) {
	const mode = "DATA_RECOVERY_TEST_SIGNER_HELPER"
	switch os.Getenv(mode) {
	case "echo":
		if _, err := io.Copy(os.Stdout, os.Stdin); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "empty":
		os.Exit(0)
	}
	signer := ExternalCLISigner{Command: []string{os.Args[0], "-test.run=^TestExternalSignerInput$"}}
	t.Setenv(mode, "echo")
	data := bytes.Repeat([]byte("binding\x00data"), 30000)
	got, err := signer.Sign(data)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("signed bytes=%d, error=%v", len(got), err)
	}
	t.Setenv(mode, "empty")
	if _, err := signer.Sign(nil); err == nil {
		t.Fatal("empty signature accepted")
	}
}
