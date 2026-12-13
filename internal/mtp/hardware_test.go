//go:build mtp_hardware

package mtp

import (
	"context"
	"os"
	"testing"
	"time"
)

// Explicit opt-in only. Example for an authorized test camera:
// DR_TEST_MTP_DEVICE=gphoto2 go test -count=1 -tags mtp_hardware -run TestHardwareEnumeration ./internal/mtp
func TestHardwareEnumeration(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var err error
	switch os.Getenv("DR_TEST_MTP_DEVICE") {
	case "adb":
		_, err = ListDevices(ctx)
	case "gphoto2":
		_, err = ListPTPDevices(ctx)
	case "ios":
		_, err = ListIOSDevices(ctx)
	default:
		t.Skip("set DR_TEST_MTP_DEVICE to adb, gphoto2 or ios to enable an authorized hardware smoke test")
	}
	if err != nil {
		t.Fatal(err)
	}
}
