package testutil

import (
	"testing"

	"golang.org/x/sys/windows"
)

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
