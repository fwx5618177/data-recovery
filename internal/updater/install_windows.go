package updater

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func acquireInstallLock(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, new(windows.Overlapped))
}

func trustedDirectory(path string, st os.FileInfo) bool {
	data, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return ok && data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 && trustedACL(path, false)
}

func protectedParent(path string) bool {
	return payloadPath(path) && trustedACL(path, installationElevated())
}

// Treat a failed token query as privileged. An elevated helper must not
// accept a user-writable location for a non-elevated copy of itself.
func installationElevated() bool {
	var value, size uint32
	// #nosec G103 -- TokenElevation writes one aligned DWORD.
	err := windows.GetTokenInformation(windows.GetCurrentProcessToken(), windows.TokenElevation, (*byte)(unsafe.Pointer(&value)), 4, &size)
	return err != nil || size != 4 || value != 0
}

func trustedACL(path string, elevated bool) bool {
	h, err := openInstallDirectory(path, elevated, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
	if err != nil {
		return false
	}
	_ = windows.CloseHandle(h)
	return true
}

func openInstallDirectory(path string, elevated bool, share uint32) (windows.Handle, error) {
	if !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path {
		return windows.InvalidHandle, errUnsafePath
	}
	name, err := windows.UTF16PtrFromString(`\\?\` + path)
	if err != nil {
		return windows.InvalidHandle, err
	}
	h, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return windows.InvalidHandle, err
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY ||
		!trustedHandle(h, elevated) {
		_ = windows.CloseHandle(h)
		return windows.InvalidHandle, errUnsafePath
	}
	return h, nil
}

func trustedHandle(handle windows.Handle, elevated bool) bool {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	return trustedDescriptor(sd, elevated)
}

func trustedDescriptor(sd *windows.SECURITY_DESCRIPTOR, elevated bool) bool {
	token, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return false
	}
	allowed := func(sid *windows.SID) bool {
		return sid != nil && (sid.IsWellKnown(windows.WinLocalSystemSid) || sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) ||
			sid.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464" || // TrustedInstaller
			!elevated && sid.Equals(token.User.Sid))
	}
	owner, _, err := sd.Owner()
	if err != nil || !allowed(owner) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return false
	}
	const writes = windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA |
		windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | windows.WRITE_OWNER | windows.WRITE_DAC | windows.DELETE | 0x40 // FILE_DELETE_CHILD
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil {
			return false
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		// The SID starts inline at SidStart in every ACCESS_ALLOWED_ACE.
		// #nosec G103 -- GetAce returns a variable-length Win32 ACE.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 && sid.IsWellKnown(windows.WinCreatorOwnerSid) {
			continue
		}
		if ace.Mask&writes != 0 && !allowed(sid) {
			return false
		}
	}
	return true
}

func parentGone(pid int) bool {
	if pid <= 0 || pid > 2147483647 {
		return false
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer func() { _ = windows.CloseHandle(h) }()
	state, err := windows.WaitForSingleObject(h, 0)
	return err == nil && state == windows.WAIT_OBJECT_0
}

func moveProgram(src, dst string) error {
	from, err := windows.UTF16PtrFromString(`\\?\` + src)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(`\\?\` + dst)
	if err != nil {
		return err
	}
	// Fail if another file has appeared. Never fall back to copy-and-delete.
	return windows.MoveFileEx(from, to, windows.MOVEFILE_WRITE_THROUGH)
}

var replaceFileW = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")

// Keep ACL merge failures fatal. ReplaceFileW does not support WRITE_THROUGH.
// https://learn.microsoft.com/windows/win32/api/winbase/nf-winbase-replacefilew
func replaceProgram(target, incoming, backup string) error {
	var args [3]*uint16
	for i, path := range []string{target, incoming, backup} {
		p, err := windows.UTF16PtrFromString(`\\?\` + path)
		if err != nil {
			return err
		}
		args[i] = p
	}
	if err := replaceFileW.Find(); err != nil {
		return err
	}
	// #nosec G103 -- UTF-16 strings retained for the duration of the system call.
	ok, _, err := replaceFileW.Call(uintptr(unsafe.Pointer(args[0])), uintptr(unsafe.Pointer(args[1])), uintptr(unsafe.Pointer(args[2])), 0, 0, 0)
	if ok == 0 {
		return err
	}
	return nil
}

// Resolve the identity and ACL on the actual opened file. os.Lstat resolves
// IDs lazily on Windows, so use a handle before renaming either file.
func installIdentity(path string) (os.FileInfo, error) {
	f, err := payloadOpen(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if !trustedHandle(windows.Handle(f.Fd()), installationElevated()) {
		return nil, errUnsafePath
	}
	return f.Stat()
}

func sameInstalledFile(path string, expected os.FileInfo) bool {
	actual, err := installIdentity(path)
	return err == nil && os.SameFile(expected, actual)
}

func exchangeProgram(target, stage string) error {
	return exchangeWindows(target, stage, replaceProgram)
}

// Keep the destination executable present up to the kernel replacement. The
// only preparatory move is inside the private stage. ReplaceFileW then uses
// the vacated original stage name as its backup for both install and rollback.
func exchangeWindows(target, stage string, replace func(string, string, string) error) error {
	old, err := installIdentity(target)
	if err != nil {
		return err
	}
	next, err := installIdentity(stage)
	if err != nil || os.SameFile(old, next) {
		return errUnsafePath
	}
	for _, parent := range []string{filepath.Dir(target), filepath.Dir(stage)} {
		// Deny directory renames throughout the replacement.
		h, e := openInstallDirectory(parent, installationElevated(), windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
		if e != nil {
			return e
		}
		defer func() { _ = windows.CloseHandle(h) }()
	}
	incoming := filepath.Join(filepath.Dir(stage), ".incoming-"+rand.Text())
	if err = moveProgram(stage, incoming); err != nil {
		return err
	}
	if _, e := os.Lstat(stage); !os.IsNotExist(e) || !sameInstalledFile(incoming, next) || !sameInstalledFile(target, old) {
		return errUnsafePath
	}
	if err = replace(target, incoming, stage); err == nil {
		// activate verifies identities and full digests before launching.
		return nil
	}
	// ERROR_UNABLE_TO_MOVE_REPLACEMENT_2 (1177) can leave the old
	// executable at the backup name, with no target. Restore only this
	// verified object and use no-replace moves even on the error path.
	if errors.Is(err, windows.ERROR_UNABLE_TO_MOVE_REPLACEMENT_2) && sameInstalledFile(stage, old) {
		if e := moveProgram(stage, target); e != nil {
			return errors.Join(err, e)
		}
	}
	if !sameInstalledFile(target, old) || !sameInstalledFile(incoming, next) {
		return errors.Join(err, errUnsafePath)
	}
	return errors.Join(err, moveProgram(incoming, stage))
}

func permittedInstallation(path string) bool {
	_, err := installIdentity(path)
	return err == nil
}

func setInstallPermissions(_ imageStamp, stage string) error {
	if !protectedParent(filepath.Dir(stage)) || !permittedInstallation(stage) {
		return errUnsafePath
	}
	return nil
}
