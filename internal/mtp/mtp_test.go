package mtp

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAdbAvailable_NoFalsePositive(t *testing.T) {
	toolPath(t)
	if AdbAvailable() || Gphoto2Available() || LibIMobileDeviceAvailable() {
		t.Fatal("unexpected tool on empty PATH")
	}
}

func TestListDevices_NoAdbReturnsSentinel(t *testing.T) {
	toolPath(t)
	if devices, err := ListDevices(t.Context()); !errors.Is(err, ErrAdbNotInstalled) || len(devices) != 0 {
		t.Fatalf("expected no devices and ErrAdbNotInstalled, got %+v, %v", devices, err)
	}
	if devices, err := ListPTPDevices(t.Context()); !errors.Is(err, ErrGphoto2NotInstalled) || len(devices) != 0 {
		t.Fatalf("expected no cameras and ErrGphoto2NotInstalled, got %+v, %v", devices, err)
	}
	if devices, err := ListIOSDevices(t.Context()); !errors.Is(err, ErrLibIMobileDeviceNotInstalled) || len(devices) != 0 {
		t.Fatalf("expected no phones and ErrLibIMobileDeviceNotInstalled, got %+v, %v", devices, err)
	}
}

func TestListDevices(t *testing.T) {
	toolPath(t, "adb")
	devices, err := ListDevices(t.Context())
	want := []Device{
		{Serial: "A1", State: "device", Product: "demo", Model: "Mock_Phone", TransportID: "12"},
		{Serial: "A2", State: "unauthorized"},
	}
	if err != nil || !slices.Equal(devices, want) {
		t.Fatalf("Android devices %+v, %v", devices, err)
	}
}

func TestPullDirectory_RejectsEmptyArgs(t *testing.T) {
	toolPath(t, "adb")
	for _, args := range [][3]string{{"", "src", "out"}, {"A1", "", "out"}, {"A1", "src", ""}} {
		err := PullDirectory(t.Context(), args[0], args[1], args[2])
		if err == nil || !strings.Contains(err.Error(), "参数不完整") {
			t.Fatalf("expected argument validation for %q, got %v", args, err)
		}
	}
}

func TestGphoto2_ListWhenAvailable(t *testing.T) {
	toolPath(t, "gphoto2")
	devices, err := ListPTPDevices(t.Context())
	want := []PTPDevice{{Model: "Test Camera", Port: "usb:001,003"}}
	if err != nil || !slices.Equal(devices, want) {
		t.Fatalf("PTP devices %+v, %v", devices, err)
	}
}

func TestLibIMobileDevice_ListWhenAvailable(t *testing.T) {
	toolPath(t, "idevice_id", "ideviceinfo")
	devices, err := ListIOSDevices(t.Context())
	want := []IOSDevice{
		{UDID: "IOS1", Name: "Test Phone", IOSVer: "18.1", Model: "Mock1,1", Trusted: true},
		{UDID: "IOS2", Trusted: false},
	}
	if err != nil || !slices.Equal(devices, want) {
		t.Fatalf("iOS devices %+v, %v", devices, err)
	}
}
