package disk

import (
	"encoding/json"
	"strings"
)

// smartctl -j -H -A -i. Pointers distinguish an unreported value from a
// measured zero. Do not interpret an absent health verdict as a PASS.
func parseSmartJSON(data []byte) *SmartHealth {
	var doc struct {
		Model    string `json:"model_name"`
		Serial   string `json:"serial_number"`
		Firmware string `json:"firmware_version"`
		Status   struct {
			Passed *bool `json:"passed"`
		} `json:"smart_status"`
		Smartctl struct {
			Exit int `json:"exit_status"`
		} `json:"smartctl"`
		Temp struct {
			Current int `json:"current"`
		} `json:"temperature"`
		Power struct {
			Hours uint64 `json:"hours"`
		} `json:"power_on_time"`
		ATA struct {
			Table []struct {
				ID        uint8  `json:"id"`
				Name      string `json:"name"`
				Value     uint8  `json:"value"`
				Worst     uint8  `json:"worst"`
				Threshold *uint8 `json:"thresh"`
				Raw       struct {
					Value *uint64 `json:"value"`
				} `json:"raw"`
			} `json:"table"`
		} `json:"ata_smart_attributes"`
		NVMe struct {
			Warning     *uint8  `json:"critical_warning"`
			Spare       *uint8  `json:"available_spare"`
			Minimum     *uint8  `json:"available_spare_threshold"`
			Used        *uint8  `json:"percentage_used"`
			MediaErrors *uint64 `json:"media_errors"`
			Shutdowns   uint64  `json:"unsafe_shutdowns"`
			Temperature int     `json:"temperature"`
			Hours       uint64  `json:"power_on_hours"`
		} `json:"nvme_smart_health_information_log"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil
	}
	h := &SmartHealth{Source: "smartctl", Model: strings.TrimSpace(doc.Model), Serial: strings.TrimSpace(doc.Serial), Firmware: doc.Firmware}
	if doc.Status.Passed != nil {
		h.Available, h.Healthy = true, *doc.Status.Passed
	}
	for _, a := range doc.ATA.Table {
		if a.ID == 0 || a.Raw.Value == nil {
			continue
		}
		h.addAttribute(SmartAttribute{ID: a.ID, Name: a.Name, Current: a.Value, Worst: a.Worst, Threshold: a.Threshold, Raw: *a.Raw.Value})
	}
	n := doc.NVMe
	h.CriticalWarning, h.PercentageUsed, h.AvailableSpare, h.SpareThreshold = n.Warning, n.Used, n.Spare, n.Minimum
	h.MediaErrors, h.UnsafeShutdowns = n.MediaErrors, n.Shutdowns
	if n.MediaErrors != nil {
		h.UncorrectableErrors = max(h.UncorrectableErrors, *n.MediaErrors)
	}
	h.Temperature = max(h.Temperature, doc.Temp.Current, n.Temperature)
	h.PowerOnHours = max(h.PowerOnHours, doc.Power.Hours, n.Hours)
	if h.nvmeRisk() || h.Reallocated > 0 || h.PendingSectors > 0 || h.UncorrectableErrors > 0 || doc.Smartctl.Exit&24 != 0 {
		h.Available, h.Healthy = true, false
	}
	return h
}
