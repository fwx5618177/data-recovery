//go:build !darwin && !windows && !linux

package targetrecovery

import "context"

func localDocument(context.Context, []byte, bool, bool) (documentPages, error) {
	return documentPages{}, errNoDocumentHelper
}
