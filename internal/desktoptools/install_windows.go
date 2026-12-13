package desktoptools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errInstaller = errors.New("无法确认本机 Microsoft 应用安装程序中的 WinGet，请检查注册、路径和数字签名")

// Ask Windows for this user's registered package. Ignore split resource
// packages. Reject multiple main packages rather than guessing a version.
func registeredInstaller() (string, error) {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	packages := dll.NewProc("GetPackagesByPackageFamily")
	location := dll.NewProc("GetPackagePathByFullName")
	if packages.Find() != nil || location.Find() != nil {
		return "", errInstaller
	}
	family, err := windows.UTF16PtrFromString("Microsoft.DesktopAppInstaller_8wekyb3d8bbwe")
	if err != nil {
		return "", errInstaller
	}
	names := make([]*uint16, 64)
	buf := make([]uint16, 32768)
	count, size := uint32(len(names)), uint32(len(buf))
	status, _, _ := packages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&names[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buf[0])))
	if status != 0 || count == 0 || count > uint32(len(names)) {
		return "", errInstaller
	}
	fullName := ""
	main := regexp.MustCompile(`^Microsoft\.DesktopAppInstaller_[0-9]+(\.[0-9]+){3}_(x64|arm64|x86)__8wekyb3d8bbwe$`)
	for _, item := range names[:count] {
		if name := windows.UTF16PtrToString(item); main.MatchString(name) {
			if fullName != "" {
				return "", errInstaller
			}
			fullName = name
		}
	}
	if fullName == "" {
		return "", errInstaller
	}
	id, err := windows.UTF16PtrFromString(fullName)
	if err != nil {
		return "", errInstaller
	}
	size = uint32(len(buf))
	status, _, _ = location.Call(uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buf[0])))
	if status != 0 || size == 0 || size > uint32(len(buf)) {
		return "", errInstaller
	}
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	root := filepath.Join(programs, "WindowsApps", fullName)
	if err != nil || !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 ||
		!strings.EqualFold(windows.UTF16ToString(buf[:size]), root) {
		return "", errInstaller
	}
	return filepath.Join(root, "winget.exe"), nil
}

func openInstaller() (*os.File, error) {
	path, err := registeredInstaller()
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, errInstaller
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, errInstaller
	}
	f := os.NewFile(uintptr(h), path)
	buf := make([]uint16, 32768)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	info, statErr := f.Stat()
	if err != nil || n == 0 || n >= uint32(len(buf)) || statErr != nil || !info.Mode().IsRegular() ||
		!strings.EqualFold(windows.UTF16ToString(buf[:n]), `\\?\`+path) || !trustedFile(name, h) {
		_ = f.Close()
		return nil, errInstaller
	}
	return f, nil
}

// No prompts or network lookups during a preview. Reject missing signatures
// and chains that cannot be established from the local trust store.
func trustedFile(path *uint16, handle windows.Handle) bool {
	file := windows.WinTrustFileInfo{
		Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: path, File: handle,
	}
	data := windows.WinTrustData{
		Size: uint32(unsafe.Sizeof(windows.WinTrustData{})), UIChoice: windows.WTD_UI_NONE,
		UnionChoice: windows.WTD_CHOICE_FILE, StateAction: windows.WTD_STATEACTION_VERIFY,
		RevocationChecks: windows.WTD_REVOKE_NONE, ProvFlags: windows.WTD_CACHE_ONLY_URL_RETRIEVAL,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&file),
	}
	err := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	closeErr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	return err == nil && closeErr == nil
}

func run(ctx context.Context, path string, args []string, stdout io.Writer) error {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = filepath.Dir(path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	cmd.Stdout = stdout
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return fmt.Errorf("WinGet 退出码 0x%08X", uint32(exit.ExitCode()))
	}
	return err
}
