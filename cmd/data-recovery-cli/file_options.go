package main

import (
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"data-recovery/internal/disk"
	"data-recovery/internal/recovery"
	"data-recovery/internal/types"
)

type fileOptions struct {
	command, input, output, checkpoint string
	patterns                           []string
	scan                               types.ScanOptions
	recover                            recovery.RecoverOptions
	image                              disk.ImageOptions
	maxBytes                           int64
	deep                               bool
}

var fileFlags = map[string][]string{
	"scan":             {"mode", "output", "forensic", "checkpoint"},
	"scan-resume":      {"output", "checkpoint"},
	"recover":          {"output", "filter", "allow-same-disk", "by-exif-date"},
	"scan-and-recover": {"mode", "output", "forensic", "filter", "allow-same-disk", "by-exif-date"},
	"bitlocker-detect": {"deep"},
	"usn-list":         {"max-bytes"},
	"clone":            {"output", "chunk-kib", "max-bad-percent"},
}

// Accept flags before or after the one positional argument. Reject duplicate
// flags and extra positionals so a typo cannot expand the recovery scope.
func parseFileOptions(command string, args []string) (fileOptions, error) {
	o := fileOptions{command: command, maxBytes: 64 << 20, image: disk.DefaultImageOptions()}
	values := make(map[string]string)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			if o.input != "" || strings.TrimSpace(arg) == "" {
				return o, fmt.Errorf("%s 需要且只接受一个来源", command)
			}
			o.input = arg
			continue
		}
		key, value, provided := strings.Cut(strings.TrimPrefix(arg, "--"), "=")
		if !slices.Contains(fileFlags[command], key) {
			return o, fmt.Errorf("%s 不支持参数 %q", command, arg)
		}
		if _, ok := values[key]; ok {
			return o, fmt.Errorf("重复参数 --%s", key)
		}
		switch key {
		case "allow-same-disk", "by-exif-date", "forensic", "deep":
			if !provided {
				value = "true"
				if i+1 < len(args) && (args[i+1] == "true" || args[i+1] == "false") {
					i++
					value = args[i]
				}
			}
			if value != "true" && value != "false" {
				return o, fmt.Errorf("--%s 只接受 true 或 false", key)
			}
		default:
			if !provided && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				value = args[i]
			}
			if strings.TrimSpace(value) == "" {
				return o, fmt.Errorf("--%s 缺少参数值", key)
			}
		}
		values[key] = value
	}
	if o.input == "" {
		return o, fmt.Errorf("%s 缺少来源", command)
	}
	o.output, o.checkpoint = values["output"], values["checkpoint"]
	switch command {
	case "scan", "scan-resume":
		if o.output == "" {
			o.output = "scan-report.json"
		}
	case "recover", "scan-and-recover", "clone":
		if o.output == "" {
			return o, fmt.Errorf("%s 需要 --output", command)
		}
	}
	o.scan = types.ScanOptions{Mode: types.ScanMode(values["mode"]), IncludeDeletedPartitions: values["forensic"] == "true"}
	switch o.scan.Mode {
	case "":
		o.scan.Mode = types.ScanFull
	case types.ScanFull, types.ScanDeep, types.ScanQuick:
	default:
		return o, fmt.Errorf("--mode 只接受 quick、deep 或 full")
	}
	o.recover = recovery.RecoverOptions{AllowSameDisk: values["allow-same-disk"] == "true", ArchiveByExifDate: values["by-exif-date"] == "true"}
	if filter, ok := values["filter"]; ok {
		for _, pat := range strings.Split(filter, ",") {
			pat = strings.TrimSpace(pat)
			if _, err := filepath.Match(pat, ""); err != nil || pat == "" {
				return o, fmt.Errorf("无效的 --filter 匹配式 %q", pat)
			}
			o.patterns = append(o.patterns, pat)
		}
	}
	o.deep = values["deep"] == "true"
	if s := values["max-bytes"]; s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 1 || n > 256<<20 {
			return o, fmt.Errorf("--max-bytes 需要 1 至 268435456 字节")
		}
		o.maxBytes = n
	}
	if s := values["chunk-kib"]; s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 4 || n > 16384 || n%4 != 0 {
			return o, fmt.Errorf("--chunk-kib 需要 4 至 16384 之间的 4 的倍数")
		}
		o.image.ChunkSize = n << 10
	}
	if s := values["max-bad-percent"]; s != "" {
		n, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(n) || n <= 0 || n > 100 {
			return o, fmt.Errorf("--max-bad-percent 必须大于 0 且不超过 100")
		}
		o.image.MaxBadBytesPercent = n / 100
	}
	if !disk.IsDevicePath(o.input) {
		path, err := filepath.Abs(o.input)
		if err != nil {
			return o, err
		}
		o.input = path
	}
	return o, nil
}

func matchesAnyPattern(name string, patterns []string) bool {
	for _, p := range patterns {
		if match, _ := filepath.Match(p, name); match {
			return true
		}
	}
	return len(patterns) == 0
}
