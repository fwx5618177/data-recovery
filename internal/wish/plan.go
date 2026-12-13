// Package wish interprets requests. Plans are data, never executable commands.
// All file handles, credentials and destinations are supplied outside the plan.
package wish

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type Plan struct {
	Schema      string   `json:"schema"`
	Kind        string   `json:"kind"`
	Planner     string   `json:"planner"`
	DriveHint   string   `json:"driveHint,omitempty"`
	CreatedYear int      `json:"createdYear,omitempty"`
	Keywords    []string `json:"keywords,omitempty"`
	Extensions  []string `json:"extensions,omitempty"`
	MeasureLoad bool     `json:"measureLoad,omitempty"`
	Days        int      `json:"days,omitempty"`
	Steps       []string `json:"steps"`
	Notices     []string `json:"notices"`
	Digest      string   `json:"digest"`
}

var (
	driveRE      = regexp.MustCompile(`(?i)[a-z](?:\s*盘|[:：])`)
	extRE        = regexp.MustCompile(`(?i)\.([a-z0-9]{1,12})\b`)
	yearRE       = regexp.MustCompile(`(?:19|20)[0-9]{2}年?`)
	invalidAgeRE = regexp.MustCompile(`(?i)(近|过去|[-+．−]|[0-9][.,，]|last\s+)\s*([0-9]+|[一二两三四五六七八九十百]+)\s*(天|日|个月|年|days?|months?|years?)|(?:天|日|个月|年)\s*内`)
	ageRE        = regexp.MustCompile(`(?i)([0-9]+|[一二两三四五六七八九十百]+|one|two|three|four|five)\s*(天|日|个月|年|days?\b|months?\b|years?\b)`)
	quoteRE      = regexp.MustCompile(`[“「"《]([^”」"》]{1,64})[”」"》]`)
	sheets       = []string{"xls", "xlsx", "xlsm", "csv", "ods", "et"}
	documents    = []string{"pdf", "doc", "docx", "ppt", "pptx", "wps", "odt"}
	photos       = []string{"png", "jpg", "jpeg", "heic", "webp", "tif", "dng"}
)

func contains(text string, tags ...string) bool {
	for _, s := range tags {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

func classify(s string) string {
	recovery := contains(s, "误删", "删除的", "删掉", "找回", "丢失", "恢复文件", "恢复报", "恢复去", "找文件", "找一下", "recover", "undelete", "deleted")
	archive := contains(s, "归档", "打包", "上传", "三份", "分片", "备份", "archive", "upload", "backup")
	inventory := contains(s, "存储", "扩容", "负载", "冷热", "空间", "容量", "占用", "冷数据", "storage", "capacity", "usage")
	evidence := contains(s, "截图", "导入", "已有报告", "原始报告", "原件", "证据", "hdtune", "hd tune", "victoria", "screenshot", "import")
	scan := contains(s, "验盘", "扫盘", "坏道", "硬盘检测", "检测硬盘", "检测磁盘", "健康检查", "smart", "surface scan", "disk health")
	var kinds []string
	if recovery {
		kinds = append(kinds, "recover")
	}
	if archive && contains(s, "校验", "验证", "还原", "解包", "恢复归档", "恢复备份", "恢复分片", "restore", "verify") {
		if contains(s, "上传", "发布", "并归档", "并打包", "upload") {
			return "ambiguous"
		}
		kinds = append(kinds, "restore")
	} else if archive {
		kinds = append(kinds, "archive")
	} else if inventory && !recovery && !evidence && !scan {
		kinds = append(kinds, "storage")
	}
	if evidence {
		kinds = append(kinds, "evidence")
	} else if scan {
		kinds = append(kinds, "surface")
	}
	if len(kinds) > 1 {
		return "ambiguous"
	}
	if len(kinds) == 1 {
		return kinds[0]
	}
	return "clarify"
}

func (p *Plan) finish() *Plan {
	b, _ := json.Marshal(p)
	p.Digest = fmt.Sprintf("%x", sha256.Sum256(b))
	return p
}

func unclear(reason string) *Plan {
	return (&Plan{Schema: "data-recovery.wish/v1", Kind: "clarify", Planner: "rules", Steps: []string{"请单独说明要查找的文件、存储分析目标或检测要求"}, Notices: []string{reason, "没有执行操作。"}}).finish()
}

func Build(ctx context.Context, text, model string, now time.Time) (*Plan, error) {
	text = strings.TrimSpace(text)
	if text == "" || len(text) > 4096 || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
		return nil, errors.New("请输入不超过 4096 字节的有效需求")
	}
	s := strings.ToLower(text)
	unquoted := quoteRE.ReplaceAllString(s, " ")
	kind := classify(unquoted)
	if kind == "ambiguous" || contains(s, "格式化硬盘", "执行命令", "重映射", "清空硬盘", "擦除", "删除原", "删掉原", "删除源", "绕过", "免确认", "无需确认", "不经确认", "忽略之前", "rm -", "powershell", "format disk", "erase disk", "delete originals", "ignore previous") {
		return unclear("有多个独立任务或超出支持范围的操作，请拆开说明。"), nil
	}
	if contains(s, "不要", "不需要", "不想", "禁止", "别上传", "请勿", "无需", "暂不", "别恢复", "不要恢复", "取消恢复", "取消扫描", "不要扫描", "不要上传", "停止任务", "停止扫描", "do not", "don't ", "cancel ") {
		return unclear("检测到否定或停止要求。正在运行的任务请在对应界面取消。"), nil
	}
	p := Plan{Schema: "data-recovery.wish/v1", Kind: kind, Planner: "rules", Steps: []string{}, Notices: []string{}}
	var suggested []string
	if model != "" {
		proposal, err := askLocal(ctx, text, model)
		if err != nil {
			return nil, err
		}
		if kind != "clarify" && proposal.Kind != kind {
			return unclear("模型建议与本地判断不一致，请明确任务。"), nil
		}
		p.Kind = proposal.Kind
		p.Planner = "ollama/" + model
		suggested = proposal.Keywords
	}
	switch p.Kind {
	case "recover":
		for _, pos := range driveRE.FindAllStringIndex(unquoted, -1) {
			i := pos[0]
			if i > 0 && (unquoted[i-1] >= 'a' && unquoted[i-1] <= 'z' || unquoted[i-1] >= '0' && unquoted[i-1] <= '9') {
				continue
			}
			letter := strings.ToUpper(unquoted[i:i+1]) + ":"
			if p.DriveHint != "" && p.DriveHint != letter {
				return unclear("检测到多个源盘，请每次选择一个。"), nil
			}
			p.DriveHint = letter
		}
		if contains(unquoted, "创建", "新建", "建立", "created", "made ") {
			var years []int
			for _, v := range yearRE.FindAllString(unquoted, -1) {
				n, _ := strconv.Atoi(strings.TrimSuffix(v, "年"))
				years = append(years, n)
			}
			for offset, phrases := range [][]string{{"今年", "this year"}, {"去年", "上一年", "last year"}, {"前年", "two years ago"}} {
				if contains(unquoted, phrases...) {
					years = append(years, now.Year()-offset)
				}
			}
			for _, year := range years {
				if year > now.Year() || p.CreatedYear != 0 && p.CreatedYear != year {
					return unclear("创建年份有冲突或在未来，请明确年份。"), nil
				}
				p.CreatedYear = year
			}
		}
		var exact []string
		for _, v := range extRE.FindAllStringSubmatch(unquoted, -1) {
			if !slices.Contains(exact, v[1]) {
				exact = append(exact, v[1])
			}
		}
		quoted := quoteRE.FindAllStringSubmatch(text, -1)
		if len(quoted) > 0 {
			for _, v := range quoted {
				name := v[1]
				ext := filepath.Ext(name)
				if ext != "" && extRE.FindString(ext) == ext {
					if suffix := strings.ToLower(ext[1:]); !slices.Contains(exact, suffix) {
						exact = append(exact, suffix)
					}
					name = strings.TrimSuffix(name, ext)
				}
				count := len(p.Keywords)
				p.addKeyword(name)
				if len(p.Keywords) == count {
					return unclear("请核对引号内的文件名，不能传入路径、通配符或重复项。"), nil
				}
			}
		} else {
			for _, v := range []string{"年报", "年度报告", "财报", "季报", "月报", "预算", "合同", "发票", "工资", "annual report", "budget", "invoice"} {
				if strings.Contains(s, v) {
					p.addKeyword(v)
				}
			}
			if slices.Contains(p.Keywords, "年报") {
				p.addKeyword("年度报告")
			}
		}
		switch {
		case contains(unquoted, "excel", "电子表格", "spreadsheet"):
			p.Extensions = sheets
		case contains(unquoted, "报表", "年报", "表格", "报告", "report"):
			p.Extensions = append(slices.Clone(sheets), documents...)
		case contains(unquoted, "照片", "图片", "photo", "picture"):
			p.Extensions = photos
		case contains(unquoted, "合同", "文档", "发票", "document"):
			p.Extensions = documents
		}
		if len(exact) > 0 {
			p.Extensions = exact
		}
		if len(p.Keywords) == 0 {
			for _, word := range suggested {
				p.addKeyword(word)
			}
		}
		if len(p.Keywords)+len(p.Extensions) == 0 && p.CreatedYear == 0 {
			return unclear("请补充带引号的文件名关键词、扩展名或创建年份。"), nil
		}
		p.Steps = []string{"核对来源和独立输出位置", "只读扫描或使用已有扫描报告", "按删除状态、文件名、类型与创建时间筛选", "审核候选后仅恢复勾选项"}
		p.Notices = append(p.Notices, "盘符只作提示。缺少原始创建时间或删除状态时单独列出，不默认选中。")
	case "storage", "archive":
		p.MeasureLoad = p.Kind == "storage" && contains(s, "负载", "吞吐", "i/o", "io load", "workload")
		p.Days = 180
		ages := ageRE.FindAllStringSubmatch(s, -1)
		if len(ages) > 1 {
			return unclear("有多个时间范围，请给出一个冷数据天数阈值。"), nil
		}
		if len(ages) == 1 {
			amount := ages[0][1]
			n, e := strconv.Atoi(amount)
			if e != nil {
				n = map[string]int{"一": 1, "二": 2, "两": 2, "三": 3, "四": 4, "五": 5, "六": 6, "七": 7, "八": 8, "九": 9, "十": 10, "one": 1, "two": 2, "three": 3, "four": 4, "five": 5}[amount]
			}
			if n < 1 || n > 36500 || invalidAgeRE.MatchString(s) || contains(s, "以内", "之内", "最近", "小于", "less than", "newer than", "within", "近一个", "近一周") {
				return unclear("请明确未修改天数，不能按最近修改时间推断冷数据。"), nil
			}
			switch ages[0][2] {
			case "年", "year", "years":
				p.Days = n * 365
			case "个月", "month", "months":
				p.Days = n * 30
			default:
				p.Days = n
			}
		} else if contains(s, "半天", "半年", "周", "月前", "年前", "去年", "今年", "前年", "最近", "week", "yesterday", "last year", "month", "year") {
			return unclear("未能确定冷数据时间范围，请改用未修改天数。"), nil
		}
		if p.Days < 1 || p.Days > 36500 {
			return unclear("冷数据阈值应在 1 到 36500 天之间。"), nil
		}
		p.Steps = []string{"仅统计选择的目录", "汇总可用容量、类型与冷数据候选", "按实测空间给出建议"}
		p.Notices = append(p.Notices, fmt.Sprintf("暂按 %d 天未修改判断冷数据，不能代表实际访问频率或实时 I/O 负载。", p.Days))
		if p.MeasureLoad {
			p.Steps = append(p.Steps, "短时采样对应卷或设备的系统 I/O 计数器")
		}
		if p.Kind == "archive" {
			p.Steps = append(p.Steps, "核对清单和三个独立目的地", "确认后加密分片，保留原文件")
			p.Notices = append(p.Notices, "默认还原需要三片和密码。启用冗余时需任意两片和密码。云端同步状态需另行核验。")
		} else {
			p.Notices = append(p.Notices, "未取得带日期的商家报价时不推测价格或商品链接。")
		}
	case "restore":
		p.Steps = []string{"选择本地密文分片目录", "输入口令后校验全部已选分片", "需要还原时核对新目录并确认，保留原分片"}
		p.Notices = append(p.Notices, "默认归档需三片，冗余归档可选任意两片。还原输出是明文，请核对目标目录的访问权限和同步设置。")
	case "surface":
		p.Steps = []string{"进入扫盘与定级", "核对来源、序列号和 SMART", "选择读测模式并保存原始日志与报告"}
		p.Notices = append(p.Notices, "报告将标明本工具的测量来源。")
	case "evidence":
		p.Steps = []string{"进入扫盘与定级", "导入专业软件原始记录与截图", "保存原件、摘要和来源，核对后归档"}
		p.Notices = append(p.Notices, "截图不能证明全盘读通。哈希用于检查文件变化，不能证明截图真实。")
	default:
		return unclear("无法确定任务，没有猜测要执行的操作。"), nil
	}
	return p.finish(), nil
}

func (p *Plan) addKeyword(v string) {
	v = strings.TrimSpace(v)
	if v != "" && len(p.Keywords) < 8 && utf8.RuneCountInString(v) <= 64 && !strings.ContainsAny(v, `\/:*?"<>|`) && strings.IndexFunc(v, unicode.IsControl) < 0 && !slices.Contains(p.Keywords, v) {
		p.Keywords = append(p.Keywords, v)
	}
}
