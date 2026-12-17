//go:build !windows

package testutil

import "testing"

// ProtectInstallFixture is only needed to restrict inherited Windows ACLs.
// The Unix fixture directory is already created with mode 0700.
func ProtectInstallFixture(testing.TB, string) {}

// UserOwnedInstallChildren applies only to elevated Windows tokens.
func UserOwnedInstallChildren(testing.TB, string) bool { return false }
