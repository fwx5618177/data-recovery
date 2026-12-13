package disk

import "testing"

func TestAPFSStoresOverlap(t *testing.T) {
	data := []byte(`{"Containers":[
		{"ContainerReference":"disk4","PhysicalStores":[{"DeviceIdentifier":"disk0s2"},{"DeviceIdentifier":"disk1s1"}]},
		{"ContainerReference":"disk5","PhysicalStores":[{"DeviceIdentifier":"disk1s2"}]}
	]}`)
	for source, want := range map[string]bool{"/dev/disk0": true, "/dev/disk1": true, "/dev/disk5": true, "/dev/disk2": false} {
		if same, err := apfsStoresOverlap(data, source, "/dev/disk4"); err != nil || same != want {
			t.Errorf("source=%s overlap=%t err=%v", source, same, err)
		}
	}
	for _, invalid := range []string{`invalid`, `{}`, `{"Containers":[{}]}`, `{"Containers":[{"ContainerReference":"disk4","PhysicalStores":[]}]}`, `{"Containers":[{"ContainerReference":"disk4","PhysicalStores":[{}]}]}`} {
		if _, err := apfsStoresOverlap([]byte(invalid), "/dev/disk0", "/dev/disk4"); err == nil {
			t.Errorf("malformed map accepted: %s", invalid)
		}
	}
}
