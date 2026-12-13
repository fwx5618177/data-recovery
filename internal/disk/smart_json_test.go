package disk

import "testing"

func TestSmartJSONEvidence(t *testing.T) {
	h := parseSmartJSON([]byte(`{"smart_status":{"passed":true},"serial_number":" NV-1 ","nvme_smart_health_information_log":{"critical_warning":0,"percentage_used":0,"media_errors":0,"available_spare":97,"available_spare_threshold":10,"power_on_hours":400,"temperature":41}}`))
	if h == nil || !h.Healthy || h.HasCriticalIssue() || h.Serial != "NV-1" || h.PercentageUsed == nil || *h.PercentageUsed != 0 || h.PowerOnHours != 400 || h.Temperature != 41 {
		t.Fatal(h)
	}
	for _, doc := range []string{`{"smart_status":{"passed":false}}`, `{"smart_status":{"passed":true},"smartctl":{"exit_status":8}}`, `{"nvme_smart_health_information_log":{"media_errors":4}}`, `{"ata_smart_attributes":{"table":[{"id":197,"raw":{"value":1}}]}}`} {
		if h := parseSmartJSON([]byte(doc)); h == nil || !h.HasCriticalIssue() {
			t.Fatal(doc)
		}
	}
	if parseSmartJSON([]byte(`{"smart_status":{}}`)).Available || parseSmartJSON([]byte("invalid")) != nil {
		t.Fatal("missing fields classified as passing")
	}
}
func TestMergeSmartPreservesWarnings(t *testing.T) {
	h := parseSmartJSON([]byte(`{"smart_status":{"passed":true},"temperature":{"current":61},"serial_number":"A","ata_smart_attributes":{"table":[{"id":5,"raw":{"value":0}}]}}`))
	second := parseSmartJSON([]byte(`{"smart_status":{"passed":true},"serial_number":"A","ata_smart_attributes":{"table":[{"id":5,"raw":{"value":2}},{"id":197,"raw":{"value":0}},{"id":198,"raw":{"value":0}}]}}`))
	h = combineSmart(h, second)
	if len(h.Attributes) != 3 || h.Attributes[0].Raw != 2 || !h.HasCriticalIssue() || h.Temperature != 61 {
		t.Fatal(h)
	}
	second.Serial = "B"
	if combineSmart(h, second).Source != "identity-conflict" {
		t.Fatal("conflicting serial numbers")
	}
	if !parseSmartctlOutput("SMART Health Status: FAILED\nSMART Health Status: OK").HasCriticalIssue() {
		t.Fatal("lost warning")
	}
}
