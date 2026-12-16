package main

import (
	_ "embed"
	"encoding/json"

	"data-recovery/internal/disk"
)

// Aggregate statistics only. Reproduce with scripts/calibrate-drive-risk.py
// and the 2013 Drive Stats archive. Never use these for a health verdict.
//
//go:embed drive-cohorts.json
var historicalData []byte

type historicalPoint struct {
	RiskSet int     `json:"riskSet"`
	P       float64 `json:"failureProbability"`
}
type historicalGroup struct {
	N        int                        `json:"n"`
	Failures int                        `json:"failures"`
	Censored int                        `json:"censored"`
	Wilson   [2]float64                 `json:"wilson95"`
	Curve    map[string]historicalPoint `json:"kaplanMeier"`
}
type historicalReference struct {
	Source   string          `json:"source"`
	Start    string          `json:"start"`
	Group    string          `json:"group"`
	Observed historicalGroup `json:"observedCohort"`
	Scope    string          `json:"scope"`
}

func cohortFor(h *disk.SmartHealth) (historicalReference, bool) {
	var ref historicalReference
	if h == nil || !h.Available || h.PercentageUsed != nil || h.CriticalWarning != nil || h.MediaErrors != nil {
		return ref, false
	}
	mask, seen := 0, 0
	for _, a := range h.Attributes {
		bit := 0
		switch a.ID {
		case 5:
			bit = 1
		case 197:
			bit = 2
		default:
			continue
		}
		if seen&bit != 0 {
			return ref, false
		}
		seen |= bit
		if a.Raw > 0 {
			mask |= bit
		}
	}
	if seen != 3 {
		return ref, false
	}
	var data struct {
		Source string `json:"source"`
		Test   struct {
			Start  string                     `json:"start"`
			Groups map[string]historicalGroup `json:"groups"`
		} `json:"test"`
	}
	if json.Unmarshal(historicalData, &data) != nil {
		return ref, false
	}
	group := []string{"clear", "reallocated", "pending", "both"}[mask]
	obs, ok := data.Test.Groups[group]
	if !ok || obs.N < 100 {
		return ref, false
	}
	return historicalReference{data.Source, data.Test.Start, group, obs, "仅供核对 2013 年历史样本。按 ATA 5、197 原始值是否为正分组，不能预测本盘寿命或作为换盘阈值。"}, true
}
