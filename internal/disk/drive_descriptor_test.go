package disk

import (
	"errors"
	"slices"
	"testing"
	"unicode/utf16"
)

func TestWindowsPhysicalDriveList(t *testing.T) {
	names := utf16.Encode([]rune("C:\x00PhysicalDrive19\x00physicalDRIVE0\x00PhysicalDrive123\x00PhysicalDrive01\x00PhysicalDrive-1\x00PhysicalDrive0\x00PhysicalDrive1\\Partition1\x00PhysicalDrive\x00PhysicalDrive4294967296\x00\x00"))
	calls := 0
	indices, err := physicalDriveIndices(func(b []uint16) (int, bool, error) {
		calls++
		if calls == 1 {
			return 0, true, errors.New("insufficient buffer")
		}
		return copy(b, names), false, nil
	})
	if err != nil || !slices.Equal(indices, []int{0, 19, 123}) || calls != 2 {
		t.Fatal(indices, err, calls)
	}
	for _, query := range []func([]uint16) (int, bool, error){
		func(b []uint16) (int, bool, error) { return len(b) + 1, false, nil },
		func(b []uint16) (int, bool, error) { return copy(b, names[:5]), false, nil },
		func([]uint16) (int, bool, error) { return 0, true, errors.New("grow") },
		func([]uint16) (int, bool, error) { return 0, false, errors.New("query failed") },
	} {
		if _, err := physicalDriveIndices(query); err == nil {
			t.Fatal("accepted invalid device list")
		}
	}
}

func TestWindowsDriveMetadata(t *testing.T) {
	d := make([]byte, 88)
	d[16], d[28] = 40, 7
	copy(d[40:], "External Disk")
	if name, bus, removable := physicalDriveMetadata(d); name != "External Disk" || bus != "USB" || removable {
		t.Fatal(name, bus, removable)
	}
	d[10], d[28], d[40] = 1, 12, 1
	if name, bus, removable := physicalDriveMetadata(d); name != "" || bus != "SD" || !removable {
		t.Fatal(name, bus, removable)
	}
	if name, bus, removable := physicalDriveMetadata(d[:27]); name != "" || bus != "" || removable {
		t.Fatal(name, bus, removable)
	}
}
