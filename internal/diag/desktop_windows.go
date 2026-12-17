//go:build windows

package diag

import "golang.org/x/sys/windows"

// Use the Windows shell's redirected Desktop, including OneDrive and
// localized paths. KnownFolderPath also releases the shell-allocated memory.
func resolveRealDesktopPath() string {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	if err != nil {
		return ""
	}
	return dir
}

// DocumentsDir follows folder redirection, including OneDrive.
func DocumentsDir() string {
	dir, _ := windows.KnownFolderPath(windows.FOLDERID_Documents, 0)
	return dir
}
