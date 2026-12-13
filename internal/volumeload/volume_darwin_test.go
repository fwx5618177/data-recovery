package volumeload

import (
	"strings"
	"testing"
)

func TestOnlySelectedPhysicalStore(t *testing.T) {
	const record = `<dict><key>DeviceIdentifier</key><string>disk4s2</string><key>Name</key><string>disk0</string></dict>`
	const plist = `<plist><dict><key>Containers</key><array><dict><key>ContainerReference</key><string>disk8</string><key>PhysicalStores</key><array>` + record + `</array><key>Volume</key><dict><key>DeviceIdentifier</key><string>disk8s1</string></dict></dict></array></dict></plist>`
	var id string
	var err error
	if id, err = singleAPFSStore([]byte(plist), "disk8"); err != nil || id != "disk4" {
		t.Fatal(id, err)
	}
	for _, bad := range []string{strings.Replace(plist, "disk8", "disk9", 1), strings.Replace(plist, record, record+record, 1), strings.Replace(plist, "disk4s2", "-d", 1), strings.Replace(plist, "DeviceIdentifier", "Other", 1)} {
		if _, err = singleAPFSStore([]byte(bad), "disk8"); err == nil {
			t.Fatal(bad)
		}
	}
}
