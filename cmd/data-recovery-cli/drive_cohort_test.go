package main

import (
	"data-recovery/internal/disk"
	"testing"
)

func TestHistoricalDriveGroups(t *testing.T) {
	if _, ok := cohortFor(nil); ok {
		t.Fatal("missing device")
	}
	h := &disk.SmartHealth{Available: true}
	if _, ok := cohortFor(h); ok {
		t.Fatal("missing counters treated as zero")
	}
	for i, name := range []string{"clear", "reallocated", "pending", "both"} {
		h.Attributes = []disk.SmartAttribute{{ID: 5, Raw: uint64(i & 1)}, {ID: 197, Raw: uint64(i & 2)}}
		v, ok := cohortFor(h)
		if !ok || v.Group != name || v.Source != "Backblaze Drive Stats" || v.Observed.N == 0 || v.Observed.Failures > v.Observed.N {
			t.Fatal(name, v)
		}
		a, b, c := v.Observed.Curve["7"], v.Observed.Curve["14"], v.Observed.Curve["30"]
		if a.RiskSet == 0 || c.RiskSet == 0 || a.P > b.P || b.P > c.P || c.P > 1 || a.P < 0 {
			t.Fatal(a, b, c)
		}
	}
	h.PercentageUsed = new(uint8)
	if _, ok := cohortFor(h); ok {
		t.Fatal("NVMe is outside the cohort")
	}
}

func TestHistoricalCrossYearEvidence(t *testing.T) {
	h := &disk.SmartHealth{Available: true, Attributes: []disk.SmartAttribute{{ID: 5}, {ID: 197}}}
	v, ok := cohortFor(h)
	if !ok || v.Later == nil || v.Later.Start != "2016-02-29" || v.Later.Observed.N != 30515 || v.Later.Observed.Failures != 48 || v.Start != "2013-11-30" {
		t.Fatal(v)
	}
	h.Attributes[1].Raw = 1
	v, ok = cohortFor(h)
	if !ok || v.Later != nil {
		t.Fatal("did not suppress small cohort", v)
	}
}
