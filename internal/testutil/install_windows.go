package testutil

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

// UserOwnedInstallChildren checks the actual owner assigned to new directories
// under a protected fixture. Inheriting its ACL does not imply inheriting its
// owner. Elevated installers must reject an ordinary user's workspace.
func UserOwnedInstallChildren(t testing.TB, parent string) bool {
	t.Helper()
	token := windows.GetCurrentProcessToken()
	if !token.IsElevated() {
		return false
	}
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	child, err := os.MkdirTemp(parent, "owner-probe-")
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(child, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(child); err != nil {
		t.Fatal(err)
	}
	return owner.Equals(user.User.Sid) && !owner.IsWellKnown(windows.WinLocalSystemSid)
}

// ProtectInstallFixture sets an explicit private ACL on temporary fixture files only. The default
// TEMP of an elevated CI service can grant the non-elevated account access.
func ProtectInstallFixture(t testing.TB, path string) {
	t.Helper()
	owner := "BA"
	if !windows.GetCurrentProcessToken().IsElevated() {
		user, err := windows.GetCurrentProcessToken().GetTokenUser()
		if err != nil {
			t.Fatal(err)
		}
		owner = user.User.Sid.String()
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + owner + "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + owner + ")")
	if err != nil {
		t.Fatal(err)
	}
	sid, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	flags := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err = windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, sid, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}
