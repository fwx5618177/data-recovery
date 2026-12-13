package targetrecovery

import (
	"context"
	_ "embed"
	"encoding/json"
	"os"
	"os/exec"
)

//go:embed document_darwin.js
var documentScript string

// The interpreter runs a fixed embedded script, never a document instruction.
// Even a malformed PDF must not gain network, write or subprocess access.
const documentSandbox = `(version 1)
(allow default)
(deny network*)
(deny file-write*)
(deny file-read* (subpath "/Users") (subpath "/Volumes") (subpath "/Network")
 (subpath "/private/var/folders") (subpath "/private/tmp")
 (subpath "/private/var/root") (subpath "/private/var/tmp"))
(deny process-fork)
(deny process-exec)
(allow process-exec (literal "/usr/bin/osascript"))
(deny appleevent-send)`

func localDocument(ctx context.Context, raw []byte, pdf, ocr bool) (documentPages, error) {
	const launcher = "/usr/bin/sandbox-exec"
	const interpreter = "/usr/bin/osascript"
	for _, path := range []string{launcher, interpreter} {
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0022 != 0 {
			return documentPages{}, errNoDocumentHelper
		}
	}
	mode := "image"
	if pdf {
		mode = "pdf"
		if ocr {
			mode = "pdf-ocr"
		}
	}
	cmd := exec.CommandContext(ctx, launcher, "-p", documentSandbox, interpreter, "-l", "JavaScript", "-e", documentScript, mode)
	result, err := isolatedOutput(cmd, raw)
	defer clear(result)
	var pages documentPages
	if err != nil || json.Unmarshal(result, &pages) != nil {
		return documentPages{}, errDocument
	}
	return pages, nil
}
