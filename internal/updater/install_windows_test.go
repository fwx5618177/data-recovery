package updater

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsInstallerACL(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	for _, tc := range []struct {
		sddl             string
		normal, elevated bool
	}{
		{"O:BAD:P(A;;FA;;;BA)(A;;FA;;;SY)(A;;FR;;;BU)", true, true},
		{"O:BAD:P(A;OICIIO;FA;;;CO)(A;;FA;;;BA)", true, true},
		{"O:BAD:P(A;;FA;;;WD)", false, false},
		{"O:BAD:P(A;OICIIO;FW;;;WD)", false, false},
		{"O:BAD:P(A;;0x40;;;BU)", false, false},
		{"O:BAD:P(A;;0x100;;;BU)", false, false},
		{"O:WDD:P(A;;FA;;;BA)", false, false},
		{"O:BA", false, false},
	} {
		sd, e := windows.SecurityDescriptorFromString(tc.sddl)
		if e != nil {
			t.Fatal(tc.sddl, e)
		}
		if trustedDescriptor(sd, false) != tc.normal || trustedDescriptor(sd, true) != tc.elevated {
			t.Error("unsafe or unexpected permission result", tc.sddl)
		}
	}
	if !user.User.Sid.IsWellKnown(windows.WinLocalSystemSid) {
		sd, e := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")")
		if e != nil || !trustedDescriptor(sd, false) || trustedDescriptor(sd, true) {
			t.Fatal("current-user access was not limited to non-elevated installation", e)
		}
	}
}

// Set an explicit private ACL on temporary fixture files only. The default
// TEMP of an elevated CI service can grant the non-elevated account access.
func protectWindowsFixture(t *testing.T, path string) {
	t.Helper()
	owner := "BA"
	if !installationElevated() {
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

func windowsFixture(t *testing.T) (target, stage string, old, next os.FileInfo) {
	t.Helper()
	base := isolateConfig(t)
	root := filepath.Join(base, "priv")
	stageDir := filepath.Join(root, "stage")
	for _, dir := range []string{root, stageDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		protectWindowsFixture(t, dir)
	}
	target, stage = filepath.Join(root, "current.exe"), filepath.Join(stageDir, "new.exe")
	for _, file := range []string{target, stage} {
		if err := os.WriteFile(file, []byte(file), 0700); err != nil {
			t.Fatal(err)
		}
		protectWindowsFixture(t, file)
	}
	var err error
	if old, err = installIdentity(target); err != nil {
		t.Fatal(err)
	}
	if next, err = installIdentity(stage); err != nil {
		t.Fatal(err)
	}
	if err = setInstallPermissions(imageStamp{info: old}, stage); err != nil {
		t.Fatal(err)
	}
	return target, stage, old, next
}

func TestWindowsReplaceAndRollback(t *testing.T) {
	target, stage, old, next := windowsFixture(t)
	if err := exchangeProgram(target, stage); err != nil {
		t.Fatal(err)
	}
	if !sameInstalledFile(target, next) || !sameInstalledFile(stage, old) {
		t.Fatal("incorrect replacement or backup identity")
	}
	if err := exchangeProgram(target, stage); err != nil {
		t.Fatal(err)
	}
	if !sameInstalledFile(target, old) || !sameInstalledFile(stage, next) {
		t.Fatal("failed to roll back")
	}
}

func TestWindowsLockedTargetRetained(t *testing.T) {
	target, stage, old, next := windowsFixture(t)
	lock, err := os.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	// Go's Windows os.Open denies FILE_SHARE_DELETE.
	err = exchangeProgram(target, stage)
	_ = lock.Close()
	if err == nil || !sameInstalledFile(target, old) || !sameInstalledFile(stage, next) {
		t.Fatal("locked target or stage changed", err)
	}
}

func TestWindowsPartialReplaceRestoresBackup(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		target, stage, old, next := windowsFixture(t)
		err := exchangeWindows(target, stage, func(current, incoming, backup string) error {
			if err := moveProgram(current, backup); err != nil {
				t.Fatal(err)
			}
			if conflict {
				if err := os.WriteFile(current, []byte("another process"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			return windows.ERROR_UNABLE_TO_MOVE_REPLACEMENT_2
		})
		if !errors.Is(err, windows.ERROR_UNABLE_TO_MOVE_REPLACEMENT_2) {
			t.Fatal("replacement failure lost", err)
		}
		if conflict {
			got, e := os.ReadFile(target)
			if e != nil || string(got) != "another process" || !sameInstalledFile(stage, old) {
				t.Fatal("lost competing target or genuine backup", e)
			}
		} else if !sameInstalledFile(target, old) || !sameInstalledFile(stage, next) {
			t.Fatal("partial replacement not restored")
		}
	}
}

func TestWindowsHardlinkedStageRejected(t *testing.T) {
	target, stage, old, _ := windowsFixture(t)
	if err := os.Link(stage, stage+".link"); err != nil {
		t.Fatal(err)
	}
	if setInstallPermissions(imageStamp{info: old}, stage) == nil || exchangeProgram(target, stage) == nil || !sameInstalledFile(target, old) {
		t.Fatal("shared stage accepted")
	}
}

func TestWindowsProtectedInstaller(t *testing.T) {
	if testing.Short() {
		t.Skip("independent installer process integration")
	}
	base := isolateConfig(t)
	if protectedParent(base) {
		t.Skip("covered by TestSignedIndependentInstaller")
	}
	// When an elevated CI runner uses a user-writable TEMP, create a new
	// private subtree and verify inheritance. Never relax production ACLs.
	dir := filepath.Join(base, "installer")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	protectWindowsFixture(t, dir)
	child := filepath.Join(dir, "bin")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if !protectedParent(child) {
		t.Skip("account defaults create user-owned directories while elevated")
	}
	runSignedIndependentInstaller(t, child)
}
