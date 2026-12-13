package surfaceimport

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/unicode"
)

// Missing evidence is not equivalent to a measured zero.
type Data struct {
	NonFinal    bool     `json:"nonFinal,omitempty"`
	Tool        string   `json:"tool"`
	ToolBasis   string   `json:"toolBasis"`
	Model       string   `json:"model,omitempty"`
	Serial      string   `json:"serial,omitempty"`
	Firmware    string   `json:"firmware,omitempty"`
	Size        *int64   `json:"sizeBytes,omitempty"`
	CapacityLBA *int64   `json:"capacityLBA,omitempty"`
	Start       *int64   `json:"startLBA,omitempty"`
	End         *int64   `json:"endLBA,omitempty"`
	Last        *int64   `json:"lastLBA,omitempty"`
	Errors      *int64   `json:"errors,omitempty"`
	Warnings    *int64   `json:"warnings,omitempty"`
	LogErrors   int64    `json:"loggedErrors,omitempty"`
	LogSlow     int64    `json:"loggedAtLeast1s,omitempty"`
	Progress    *float64 `json:"progressPercent,omitempty"`
	Scanned     string   `json:"scannedData,omitempty"`
	Damaged     *float64 `json:"damagedPercent,omitempty"`
	Average     *float64 `json:"averageMBps,omitempty"`
	Elapsed     string   `json:"elapsed,omitempty"`
	Rows        int64    `json:"sampleRows,omitempty"`
}

type values map[string]string

var compact = strings.NewReplacer(" ", "", "_", "", "-", "", "%", "", "(", "", ")", "", "/", "", "\t", "")

func key(s string) string {
	k := compact.Replace(strings.ToLower(strings.TrimSpace(s)))
	switch k {
	case "software", "tool", "program", "format", "软件", "工具":
		return "tool"
	case "serial", "serialnumber", "sn", "序列号":
		return "serial"
	case "model", "devicemodel", "型号":
		return "model"
	case "fw", "firmware", "固件":
		return "firmware"
	case "sizebytes", "capacitybytes", "容量字节":
		return "size"
	case "capacitylba", "totallba", "capacitylbas", "sectors", "总扇区数":
		return "capacity"
	case "startlba", "lbastart", "起始lba":
		return "start"
	case "endlba", "lbaend", "终止lba":
		return "end"
	case "lastlba", "currentlba", "curlba", "lastblock", "当前lba":
		return "last"
	case "err", "errors", "errorcount", "errorblocks", "readerrors", "读取错误", "错误数":
		return "errors"
	case "warnings", "warningcount", "警告数":
		return "warnings"
	case "progress", "percent", "progresspercent", "progresspct", "进度":
		return "progress"
	case "damagedpercent", "damagedblockspercent", "damagedpct", "damagedblockspct", "damagedpercentage", "damagedblockspercentage", "badblockspct", "坏块率":
		return "damaged"
	case "scanneddata", "scanned", "扫描量", "已扫描":
		return "scanned"
	case "scannedbytes":
		return "scannedBytes"
	case "scannedgb", "scanneddatagb":
		return "scannedGB"
	case "elapsedtime", "elapsed", "耗时", "已用时间":
		return "elapsed"
	case "averagembs", "averagembps", "avgspeedmbs", "averagespeedmbs", "avgmbps", "averagembsec", "平均速度mbs":
		return "average"
	case "lba", "sector", "blockstart", "起始扇区":
		return "lba"
	case "latencyms", "ms", "timems", "delayms", "耗时ms", "延迟ms":
		return "ms"
	case "status", "result", "状态":
		return "status"
	case "error", "failed":
		return "error"
	}
	if (k == "damagedblocks" || k == "损坏块" || k == "坏块") && strings.Contains(s, "%") {
		return "damaged"
	}
	return ""
}
func (v values) put(k, value string) error {
	value = strings.TrimSpace(value)
	if k == "" || value == "" || value == "-" || strings.EqualFold(value, "n/a") {
		return nil
	}
	if k == "scannedBytes" {
		if n, e := strconv.ParseInt(value, 10, 64); e != nil || n < 0 {
			return errors.New("无效的已扫描字节数")
		}
		k = "scanned"
		value += " B"
	}
	if k == "scannedGB" {
		k = "scanned"
		value += " GB"
	}
	if len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
		return fmt.Errorf("字段 %s 过长或含控制字符", k)
	}
	if prev, ok := v[k]; ok && prev != value {
		return fmt.Errorf("同一份记录的 %s 存在冲突，请按设备和轮次拆分", k)
	}
	v[k] = value
	return nil
}

func number(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(strings.TrimSuffix(s, "%")), ",", "."), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) || f < 0 {
		return 0, errors.New("无效非负数")
	}
	return f, nil
}

func (v values) populate(d *Data, format string) error {
	d.NonFinal = v["nonfinal"] == "true"
	d.ToolBasis = "reported"
	tool := strings.ToLower(strings.ReplaceAll(v["tool"], " ", ""))
	if strings.HasPrefix(tool, "hdtune") {
		tool = "hdtune"
	} else if strings.HasPrefix(tool, "victoria") {
		tool = "victoria"
	} else if tool != "" {
		return errors.New("无法识别来源应用")
	}
	if format != "" && format != "auto" {
		if tool == "" {
			d.ToolBasis = "specified"
		}
		if tool != "" && tool != format {
			return errors.New("工具标识与指定格式冲突")
		}
		tool = format
	}
	if tool == "" {
		d.ToolBasis = "inferred"
		switch {
		case v["damaged"] != "":
			tool = "hdtune"
		case d.Rows > 0 || v["start"] != "" && v["end"] != "" && v["errors"] != "":
			tool = "victoria"
		}
	}
	switch tool {
	case "hdtune":
		d.Tool = "HD Tune"
	case "victoria":
		d.Tool = "Victoria"
	default:
		return errors.New("不支持的记录，缺少 HD Tune 或 Victoria 标识")
	}
	d.Model, d.Serial, d.Firmware, d.Scanned, d.Elapsed = v["model"], v["serial"], v["firmware"], v["scanned"], v["elapsed"]
	for k, dst := range map[string]**int64{"errors": &d.Errors, "warnings": &d.Warnings, "start": &d.Start, "end": &d.End, "last": &d.Last, "capacity": &d.CapacityLBA, "size": &d.Size} {
		if v[k] == "" {
			continue
		}
		n, e := strconv.ParseInt(v[k], 10, 64)
		if e != nil || n < 0 || n == 0 && (k == "capacity" || k == "size") {
			return fmt.Errorf("无效计数 %s", k)
		}
		*dst = &n
	}
	for k, dst := range map[string]**float64{"progress": &d.Progress, "damaged": &d.Damaged, "average": &d.Average} {
		if v[k] == "" {
			continue
		}
		n, e := number(v[k])
		if e != nil || k != "average" && n > 100 {
			return fmt.Errorf("无效数值 %s", k)
		}
		*dst = &n
	}
	if d.Start != nil && d.End != nil && *d.Start > *d.End ||
		d.CapacityLBA != nil && d.End != nil && *d.End >= *d.CapacityLBA ||
		d.Last != nil && (d.Start != nil && *d.Last < *d.Start || d.End != nil && *d.Last > *d.End || d.CapacityLBA != nil && *d.Last >= *d.CapacityLBA) {
		return errors.New("LBA 范围与容量不符")
	}
	if d.Damaged == nil && d.Errors == nil && d.Warnings == nil && d.Progress == nil && d.Average == nil && d.Rows == 0 && d.LogErrors+d.LogSlow == 0 {
		return errors.New("没有识别到检测结果，仅有设备信息或起始命令不能作为报告")
	}
	return nil
}

func Parse(raw []byte, format string) (*Data, error) {
	if len(raw) == 0 || len(raw) > maxInput {
		return nil, errors.New("输入为空或超出限制")
	}
	if bytes.HasPrefix(raw, []byte{0xfe, 0xff}) || bytes.HasPrefix(raw, []byte{0xff, 0xfe}) {
		var err error
		raw, err = unicode.UTF16(unicode.LittleEndian, unicode.ExpectBOM).NewDecoder().Bytes(raw)
		if err != nil {
			return nil, err
		}
	}
	raw = bytes.Trim(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}), " \n\r")
	if len(raw) == 0 || bytes.Contains(raw, []byte{0}) || !utf8.Valid(raw) || bytes.HasPrefix(raw, []byte("%PDF")) {
		return nil, errors.New("仅支持 UTF-8 或带 BOM 的 UTF-16 文本、CSV 或 JSON，不解析 PDF、截图或二进制")
	}
	v := values{}
	d := &Data{}
	var err error
	if raw[0] == '{' {
		dec := json.NewDecoder(bytes.NewReader(raw))

		err = readJSON(dec, v, 0)
		if err == nil && dec.Decode(new(any)) != io.EOF {
			return nil, errors.New("报告必须是单个 JSON 对象")
		}
	} else if err = checkLines(raw); err != nil {
		return nil, err
	} else if sep := csvSeparator(raw); sep != 0 {
		err = readCSV(raw, sep, v, d)
	} else {
		err = readText(string(raw), v, d)
	}
	if err != nil {
		return nil, err
	}
	if err = v.populate(d, format); err != nil {
		return nil, err
	}
	return d, nil
}

func readJSON(dec *json.Decoder, v values, depth int) error {
	if depth > 3 {
		return errors.New("JSON 层次过深")
	}
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return errors.New("期望单个 JSON 对象")
	}
	seen := map[string]bool{}
	for dec.More() {
		t, e := dec.Token()
		if e != nil {
			return e
		}
		name, ok := t.(string)
		if !ok || seen[name] || len(seen) > 512 {
			return errors.New("JSON 键重复或数量过多")
		}
		seen[name] = true
		var payload json.RawMessage
		if err := dec.Decode(&payload); err != nil {
			return err
		}
		if string(payload) == "null" {
			continue
		}
		switch strings.ToLower(name) {
		case "schema":
			if bytes.Contains(payload, []byte("data-recovery.")) {
				return errors.New("原生结果请用 surface-report")
			}
		case "scan", "device", "disk", "summary", "result", "metrics":
			if len(payload) > 0 && payload[0] == '{' {
				if err := readJSON(json.NewDecoder(bytes.NewReader(payload)), v, depth+1); err != nil {
					return err
				}
				continue
			}
		}
		k := key(name)
		if k == "status" {
			var status string
			if json.Unmarshal(payload, &status) == nil && nonfinalStatus(status) {
				v["nonfinal"] = "true"
			}
		}
		if k == "" || k == "status" || k == "error" || k == "lba" || k == "ms" {
			continue
		}
		var value string
		if payload[0] == '"' {
			if err := json.Unmarshal(payload, &value); err != nil {
				return err
			}
		} else {
			if !strings.ContainsRune("0123456789-", rune(payload[0])) || k == "serial" || k == "model" || k == "tool" || k == "firmware" {
				return fmt.Errorf("无效的 JSON 字段 %s", name)
			}
			value = string(payload)
		}
		if err := v.put(k, value); err != nil {
			return err
		}
	}
	_, e := dec.Token()
	return e
}

// Bound tokenizer allocations on files containing many separators.
func checkLines(raw []byte) error {
	for line := range bytes.Lines(raw) {
		if len(line) > 64<<10 {
			return errors.New("文本或 CSV 单行超过 64 KiB")
		}
	}
	return nil
}

func csvSeparator(raw []byte) rune {
	first, _, _ := bytes.Cut(raw, []byte("\n"))
	for _, sep := range []rune{',', ';', '\t'} {
		fields := bytes.Split(first, []byte(string(sep)))
		count := 0
		for _, f := range fields {
			if key(strings.Trim(string(bytes.TrimSpace(f)), "\"")) != "" {
				count++
			}
		}
		if count >= 2 {
			return sep
		}
	}
	return 0
}

func readCSV(raw []byte, sep rune, v values, d *Data) error {
	reader := csv.NewReader(bytes.NewReader(raw))
	reader.Comma = sep
	reader.TrimLeadingSpace = sep != '\t'
	reader.ReuseRecord = true
	header, err := reader.Read()
	if err != nil {
		return err
	}
	cols := map[string]int{}
	for i, name := range header {
		k := key(name)
		if k == "" {
			continue
		}
		if _, ok := cols[k]; ok {
			return fmt.Errorf("CSV 列 %s 重复", name)
		}
		cols[k] = i
	}
	_, hasLBA := cols["lba"]
	_, ms := cols["ms"]
	_, status := cols["status"]
	_, failed := cols["error"]
	samples := hasLBA && (ms || status || failed)
	for line := 2; ; line++ {
		row, e := reader.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
		if !samples && line > 2 {
			return errors.New("每份汇总 CSV 仅支持一条记录，逐块 CSV 需包含 LBA 和时间或状态列")
		}
		for k, i := range cols {
			if !samples && k == "status" && nonfinalStatus(row[i]) {
				v["nonfinal"] = "true"
			}
			switch k {
			case "lba", "ms", "error", "status":
				continue
			}
			if err := v.put(k, row[i]); err != nil {
				return err
			}
		}
		if !samples {
			continue
		}
		lba, e := strconv.ParseInt(strings.TrimSpace(row[cols["lba"]]), 10, 64)
		if e != nil || lba < 0 {
			return fmt.Errorf("CSV 第 %d 行 LBA 无效", line)
		}
		isError := false
		for _, k := range []string{"status", "error"} {
			if i, ok := cols[k]; ok {
				switch strings.ToLower(strings.TrimSpace(row[i])) {
				case "0", "false", "ok", "good", "正常", "success":
				case "1", "true", "error", "failed", "err", "timeout", "bad", "unc", "错误":
					isError = true
				case "":
					if !ms || strings.TrimSpace(row[cols["ms"]]) == "" {
						return fmt.Errorf("第 %d 行没有有效读测值", line)
					}
				default:
					return fmt.Errorf("第 %d 行读测状态无法识别", line)
				}
			}
		}
		if isError {
			d.LogErrors++
		} else if ms {
			n, e := number(row[cols["ms"]])
			if e != nil {
				return fmt.Errorf("CSV 第 %d 行耗时无效", line)
			}
			if n >= 1000 {
				d.LogSlow++
			}
		}
		d.Rows++
	}
	return nil
}

var (
	hdHeader    = regexp.MustCompile(`(?i)^HD\s*Tune(?: +Pro)?(?: [0-9.]+)? *[:：] *(.+?) +(Error Scan|Read Benchmark|Benchmark|File Benchmark|错误扫描|错误检测)$`)
	lbaRange    = regexp.MustCompile(`(?i)\bLBA *= *([0-9]+) *\.\. *([0-9]+)`)
	summaryTime = regexp.MustCompile(`(?i)\btime +((?:[0-9]+ +(?:hours?|minutes?|seconds?) *)+|[0-9]+:[0-9]+:[0-9]+)`)
	lastBlock   = regexp.MustCompile(`(?i)Last block at +([0-9]+)`)
	resultLine  = regexp.MustCompile(`(?i)Warnings? *[-:=] *([0-9]+) *, *Errors? *[-:=] *([0-9]+)`)
	speed       = regexp.MustCompile(`(?i)(?:Average|平均速度) *[:：=]? *([0-9]+(?:[.,][0-9]+)?) *MB/(?:sec|s)\b`)
	capacity    = regexp.MustCompile(`(?i)^Capacity *:? *([0-9]+) +LBAs?$`)
	stamp       = regexp.MustCompile(`^[0-9]{1,2}:[0-9]{2}:[0-9]{2}\s*:?\s*`)
	warningLine = regexp.MustCompile(`(?i)block start at +[0-9]+.*?= *([0-9]+) *ms`)
)

func readText(raw string, v values, d *Data) error {
	hd, vc := false, false
	var starts, results int
	for line := range strings.Lines(raw) {
		line = stamp.ReplaceAllString(strings.TrimSpace(line), "")
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if interruptedLine.MatchString(line) {
			v["nonfinal"] = "true"
		}
		hd = hd || strings.HasPrefix(lower, "hd tune") || strings.HasPrefix(lower, "hdtune")
		vc = vc || strings.HasPrefix(lower, "victoria") || strings.HasPrefix(lower, "starting victoria") || strings.Contains(lower, "scan results: warnings")
		if m := hdHeader.FindStringSubmatch(line); m != nil {
			if err := v.put("model", strings.TrimSpace(m[1])); err != nil {
				return err
			}
			continue
		}
		for _, pair := range strings.Split(strings.ReplaceAll(line, "；", ";"), ";") {
			pair = strings.TrimSpace(pair)
			if match := capacity.FindStringSubmatch(pair); match != nil {
				if err := v.put("capacity", match[1]); err != nil {
					return err
				}
				continue
			}
			i := strings.IndexAny(pair, "=:：")
			if i < 0 {
				continue
			}
			k := key(pair[:i])
			val := strings.TrimSpace(strings.TrimLeft(pair[i:], "=:："))
			label := compact.Replace(strings.ToLower(pair[:i]))
			if (label == "damagedblocks" || label == "损坏块" || label == "坏块") && strings.HasSuffix(val, "%") {
				k = "damaged"
			}
			if k == "status" && nonfinalStatus(val) {
				v["nonfinal"] = "true"
			}
			if k == "lba" || k == "status" || k == "error" || k == "ms" {
				continue
			}
			if err := v.put(k, val); err != nil {
				return err
			}
		}
		if m := lbaRange.FindStringSubmatch(line); m != nil {
			vc = true
			starts++
			if starts > 1 {
				return errors.New("检测到多轮起始标记，请按轮次拆分日志")
			}
			if err := v.put("start", m[1]); err != nil {
				return err
			}
			if err := v.put("end", m[2]); err != nil {
				return err
			}
		}
		if m := resultLine.FindStringSubmatch(line); m != nil {
			results++
			if results > 1 {
				return errors.New("检测到多轮结果，请按轮次拆分日志")
			}
			if tm := summaryTime.FindStringSubmatch(line); tm != nil {
				if err := v.put("elapsed", tm[1]); err != nil {
					return err
				}
			}
			if err := v.put("warnings", m[1]); err != nil {
				return err
			}
			if err := v.put("errors", m[2]); err != nil {
				return err
			}
		}
		if m := lastBlock.FindStringSubmatch(line); m != nil {
			if err := v.put("last", m[1]); err != nil {
				return err
			}
		}
		if m := speed.FindStringSubmatch(line); m != nil {
			if err := v.put("average", m[1]); err != nil {
				return err
			}
		}
		if strings.Contains(lower, "block start at") && strings.Contains(lower, "read error") {
			d.LogErrors++
		}
		if m := warningLine.FindStringSubmatch(line); m != nil {
			n, e := number(m[1])
			if e != nil {
				return e
			}
			if n >= 1000 {
				d.LogSlow++
			}
		}
	}
	if hd && vc {
		return errors.New("报告包含多种工具，请拆分后导入")
	}
	if hd {
		return v.put("tool", "hdtune")
	}
	if vc {
		return v.put("tool", "victoria")
	}
	return nil
}
