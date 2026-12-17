package disk

import "testing"

func TestMediaInventory(t *testing.T) {
	drives, err := parseMedia([]byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><array>
<dict><key>BSD Name</key><string>disk10</string><key>Size</key><integer>15000000000000</integer><key>Whole</key><true/><key>Ejectable</key><true/></dict>
<dict><key>BSD Name</key><string>disk3s1</string><key>Whole</key><false/></dict>
<dict><key>BSD Name</key><string>disk3</string><key>Whole</key><true/><key>Size</key><integer>100</integer></dict>
<dict><key>BSD Name</key><string>disk3/../bad</string><key>Whole</key><true/></dict>
</array></plist>`))
	if err != nil || len(drives) != 2 || drives[0].Path != "/dev/disk3" || drives[0].IsRemovable || !drives[1].IsRemovable || drives[1].Size != 15000000000000 {
		t.Fatal(drives, err)
	}
	if _, err := parseMedia([]byte("bad")); err == nil {
		t.Fatal("malformed inventory")
	}
}
