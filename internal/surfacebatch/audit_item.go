package surfacebatch

import (
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"

	"data-recovery/internal/surface"
)

func (a *nativeAudit) resultFile(name string) (*surface.Result, string, error) {
	var r surface.Result
	sum, err := a.json(name, 1<<20, &r)
	if err != nil {
		return nil, "", err
	}
	if r.Validate() != nil || !reflect.DeepEqual(r.Grade, r.Assess()) {
		return nil, "", fmt.Errorf("%s 读测数据或定级结果不一致", name)
	}
	return &r, sum, nil
}

func itemMatches(it Item, r *surface.Result) bool {
	var model, serial string
	if r.Before != nil {
		model, serial = r.Before.Model, r.Before.Serial
	}
	smart := r.Before != nil && r.After != nil && r.Before.Available && r.After.Available
	return it.ID == r.ID && it.Source == r.Source && it.Size == r.Size && it.Status == r.Status && it.Pass == r.Pass &&
		it.Model == model && it.Serial == serial && it.SmartAvailable == smart && it.FullRead == r.FullRead() && it.Risk == r.Risk() &&
		it.ReadBytes == r.Read && it.Errors == r.Errors && it.Slow == r.Bins[4] && reflect.DeepEqual(it.Grade, r.Grade)
}

func (a *nativeAudit) checkItem(i int, dir string, it Item) error {
	final, hash, err := a.resultFile(dir + "/result.json")
	if err != nil {
		return err
	}
	if !itemMatches(it, final) {
		return errors.New("索引项与单盘结果不符")
	}
	if err = a.report(dir+"/report", final.HTML); err != nil {
		return err
	}
	if a.plan == nil {
		if it.Disposition != "" || it.PreviousDirectory != "" || it.Error != final.Error || !a.absent(dir+"/progress.json") || !a.absent(dir+"/blocks.jsonl") {
			return errors.New("离线批次的结果来源不明确")
		}
		return nil
	}
	plan := a.plan
	var carry step
	if len(plan.Carry) > 0 {
		carry = plan.Carry[i]
	}
	wantError := final.Error
	if carry.Action == "blocked" && carry.Reason != "" {
		wantError = errors.Join(errors.New(carry.Reason), nonempty(wantError)).Error()
	}
	if it.ID != fmt.Sprintf("%s-%02d", plan.Prefix, i+1) || plan.Paths[i] != it.Source ||
		carry.Action != it.Disposition || carry.Original != it.PreviousDirectory || it.Error != wantError ||
		final.Pass < 1 || len(final.History) != final.Pass-1 {
		return errors.New("原生结果与批次计划不符")
	}
	progress, err := a.hash(dir+"/progress.json", 1<<20, nil)
	if err != nil {
		return err
	}
	if progress != hash {
		return errors.New("结束进度与结果文件不符")
	}
	// A queued image may have disappeared before surface.Run created its
	// first log. The engine then publishes an explicit zero-read failure.
	if final.Status == "failed" && final.Size == 0 && final.Blocks == 0 && final.Error == "镜像不可用或已变化，未开始读取" &&
		(carry.Action == "" || carry.Action == "pending") && a.absent(dir+"/blocks.jsonl") && a.absent(dir+"/anomalies.jsonl") {
		if final.Options != plan.Opt || final.Pass != 1 || final.IsDevice {
			return errors.New("未读测项与计划不符")
		}
		a.result.Warnings = append(a.result.Warnings, dir+" 的镜像在开始读测前不可用。此项只有失败记录，没有逐块日志。")
		return nil
	}
	first := 1
	var seed *surface.Result
	switch carry.Action {
	case "", "pending":
		if carry.Digest != "" {
			return errors.New("新测项含有来源不明的快照")
		}
	case "reused", "blocked", "resumed":
		var seedHash string
		seed, seedHash, err = a.resultFile(".previous/" + dir + "/progress.json")
		if err != nil {
			return err
		}
		digest, err := snapshotDigest(seed)
		if err != nil || digest != carry.Digest || seed.Source != it.Source || seed.Pass < 1 || seed.Pass > final.Pass ||
			seed.Fingerprint != final.Fingerprint || len(seed.History) != seed.Pass-1 ||
			!slices.Equal(seed.History, final.History[:seed.Pass-1]) {
			return errors.New("续扫快照与计划不符")
		}
		if carry.Action != "resumed" {
			if seedHash != hash || !a.absent(dir+"/blocks.jsonl") {
				return errors.New("沿用记录与本批结果不一致")
			}
			return nil
		}
		first = seed.Pass
		if seed.Status == "complete" || seed.Status == "partial" {
			if first >= final.Pass || seed.Round() != final.History[first-1] {
				return errors.New("已完成轮次与历史不一致")
			}
			first++
			seed = nil
		}
	default:
		return errors.New("续扫方式未知")
	}
	for pass := first; pass <= final.Pass; pass++ {
		r := final
		if final.Options.Passes > 1 {
			var roundHash string
			r, roundHash, err = a.resultFile(fmt.Sprintf("%s/pass-%02d.json", dir, pass))
			if err != nil {
				return err
			}
			if pass == final.Pass && roundHash != hash || pass < final.Pass && (r.Round() != final.History[pass-1] ||
				(r.Status != "complete" && r.Status != "partial") || r.Errors != 0 || r.Risk()) {
				return errors.New("分轮结果与最终历史不符")
			}
		}
		opts := plan.Opt
		if len(plan.Serials) > 0 {
			opts.Serial = plan.Serials[i]
		}
		if len(plan.DeviceIDs) > 0 {
			opts.DeviceID = plan.DeviceIDs[i]
		}
		if pass > 1 && r.IsDevice && opts.Serial == "" && opts.DeviceID == "" {
			opts.Serial = r.Fingerprint
		}
		actual := r.Options
		actual.ResumeFrom = ""
		if r.Pass != pass || r.ID != final.ID || r.Source != final.Source || r.Size != final.Size || r.Sector != final.Sector ||
			r.Fingerprint != final.Fingerprint || !slices.Equal(r.History, final.History[:pass-1]) || opts != actual ||
			(r.Options.ResumeFrom != "") != (carry.Action == "resumed" && pass == first) {
			return errors.New("轮次、来源或读测参数与计划不符")
		}
		if err = a.logs(dir, r, seed); err != nil {
			return err
		}
		seed = nil
	}
	return nil
}

func (a *nativeAudit) logs(dir string, r *surface.Result, prior *surface.Result) error {
	prefix := dir + "/"
	if r.Pass > 1 {
		prefix += fmt.Sprintf("pass-%02d-", r.Pass)
	}
	var anomalies string
	const limit = 64 << 30
	_, err := a.hash(prefix+"blocks.jsonl", limit, func(reader io.Reader) error {
		var e error
		anomalies, e = r.AuditLog(a.ctx, reader, prior)
		return e
	})
	if err != nil {
		return err
	}
	hash, err := a.hash(prefix+"anomalies.jsonl", limit, nil)
	if err != nil {
		return err
	}
	if hash != anomalies {
		return fmt.Errorf("%s 异常日志与逐块记录不符", prefix)
	}
	return nil
}
