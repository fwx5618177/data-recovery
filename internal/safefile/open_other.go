//go:build !darwin && !linux && !windows

package safefile

import (
	"errors"
	"os"
)

// Match the platforms supported by storageplan's file identity checks.
func OpenNoFollow(string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}
