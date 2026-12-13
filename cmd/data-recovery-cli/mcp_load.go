package main

import (
	"errors"
	"strings"

	"data-recovery/internal/volumeload"
)

// Only these fields may cross the stdio boundary. In particular, a raw
// Reading also contains the absolute directory, device name and OS errors.
type mcpLoad struct {
	Directories []int    `json:"directories"`
	Available   bool     `json:"available"`
	Interface   string   `json:"interface,omitempty"`
	IntervalMs  int64    `json:"intervalMs,omitempty"`
	ReadBps     *float64 `json:"readBps,omitempty"`
	WriteBps    *float64 `json:"writeBps,omitempty"`
	TotalBps    *float64 `json:"totalBps,omitempty"`
	BusyPercent *float64 `json:"busyPercent,omitempty"`
}

// macOS supplies the bus name as a free-form string. Only expose recognized
// interface types instead of forwarding arbitrary system text.
func mcpInterface(bus string) string {
	for _, name := range []string{"NVMe", "SCSI", "ATA", "SATA", "SAS", "USB", "SD", "MMC", "VirtIO", "PCI", "PCIe", "PCI-Express", "Thunderbolt", "FireWire", "Apple Fabric", "Secure Digital"} {
		if strings.EqualFold(bus, name) {
			return name
		}
	}
	return ""
}

func (s *mcpSession) summarizeLoad(ids []int, rows []volumeload.Reading) ([]mcpLoad, error) {
	if len(ids) != len(rows) || s.validateRoot() != nil {
		return nil, errors.New("未能核对采样范围")
	}
	// A volume counter covers all I/O on that volume. Listing all matching
	// directory IDs on the same reading prevents counting it more than once.
	seen := make(map[[2]string]int)
	out := make([]mcpLoad, 0, len(ids))
	for i, id := range ids {
		r := rows[i]
		if id < 1 || id > len(s.inventory) || s.inventory[id-1].path != r.Directory || !s.inventory[id-1].current() {
			return nil, errors.New("采样目录与授权不符")
		}
		row := mcpLoad{Directories: []int{id}, Available: r.Available}
		if r.Available {
			if r.Device != "" {
				key := [2]string{r.Scope, r.Device}
				if n, ok := seen[key]; ok {
					out[n].Directories = append(out[n].Directories, id)
					continue
				}
				seen[key] = len(out)
			}
			row.Interface, row.IntervalMs = mcpInterface(r.Interface), r.IntervalMs
			row.ReadBps, row.WriteBps, row.TotalBps, row.BusyPercent = r.ReadBps, r.WriteBps, r.TotalBps, r.BusyPercent
		}
		out = append(out, row)
	}
	return out, nil
}
