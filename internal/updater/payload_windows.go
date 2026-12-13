package updater

import (
	"os"

	"golang.org/x/sys/windows"
)

func payloadSingleLink(f *os.File) bool {
	var data windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &data) == nil && data.NumberOfLinks == 1
}
