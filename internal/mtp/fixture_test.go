package mtp

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Give the real exec.LookPath and exec.Command an isolated, cross-platform
// tool directory. A copied test executable answers only the listed queries.
func toolPath(t *testing.T, tools ...string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", dir)
	t.Setenv("PATHEXT", ".EXE")
	t.Setenv("NoDefaultCurrentDirectoryInExePath", "1")
	t.Setenv("DR_MTP_FIXTURE", "1")
	t.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	for _, name := range tools {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		src, err := os.Open(exe)
		if err != nil {
			t.Fatal(err)
		}
		dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if err != nil {
			src.Close()
			t.Fatal(err)
		}
		_, err = io.Copy(dst, src)
		src.Close()
		closeErr := dst.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("copy fixture: %v, close: %v", err, closeErr)
		}
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("DR_MTP_FIXTURE") == "1" {
		tool := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
		switch tool {
		case "adb", "gphoto2", "idevice_id", "ideviceinfo":
			os.Exit(fakeTool(tool, os.Args[1:]))
		}
	}
	os.Exit(m.Run())
}

func fakeTool(name string, args []string) int {
	switch name + " " + strings.Join(args, " ") {
	case "adb devices -l":
		fmt.Print("List of devices attached\r\nA1 device product:demo model:Mock_Phone transport_id:12\r\nA2 unauthorized\r\n")
	case "adb -s disconnected shell su -c id":
		fmt.Fprintln(os.Stderr, "adb: device 'disconnected' not found")
		return 42
	case "adb -s unprivileged shell su -c id":
		fmt.Fprintln(os.Stderr, "su: permission denied")
		return 1
	case "gphoto2 --auto-detect":
		fmt.Print("Model    Port\r\n----------------\r\nTest Camera   usb:001,003\r\nOther   invalid\r\n")
	case "idevice_id -l":
		fmt.Print("IOS1\r\nIOS2\r\n")
	case "ideviceinfo -u IOS1 -k ProductType":
		fmt.Println("Mock1,1")
	case "ideviceinfo -u IOS1 -k ProductVersion":
		fmt.Println("18.1")
	case "ideviceinfo -u IOS1 -k DeviceName":
		fmt.Println("Test Phone")
	default:
		// Unrecognized invocations, including untrusted IOS2 metadata.
		return 91
	}
	return 0
}
