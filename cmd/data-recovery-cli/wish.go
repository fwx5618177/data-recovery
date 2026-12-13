package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"data-recovery/internal/safefile"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/targetrecovery"
	"data-recovery/internal/volumeload"
	"data-recovery/internal/wish"
)

const wishUsage = `
  wish plan --text TEXT [--model LOCAL_OLLAMA_MODEL]
  wish find --text TEXT --report REPORT_JSON [--source IMAGE_OR_DEVICE] [--model NAME]
  wish content --source SOURCE --report REPORT_JSON --review FIND_JSON --approve DIGEST --id ID ... --term TERM ... [--ocr]
  wish recover --source SOURCE --report REPORT_JSON --review FIND_JSON --approve DIGEST --id ID ... --output NEW_DIR
  wish storage --dir DIR ... [--text TEXT | --days N] [--load] [--offers QUOTES_JSON] [--part NEW_DIR (x3) [--redundant]]
  wish archive --dir DIR ... --days N --part NEW_DIR (x3) [--redundant] --approve APPROVAL --password-stdin
  wish verify --part DIR (x2 or x3) --password-stdin
  wish restore --part DIR (x2 or x3) --password-stdin --output NEW_DIR
  wish monitor --dir DIR ... --output NEW_DIR [--days N] [--load] [--samples N --interval 24h]
  wish trend --history MONITOR_DIR ... [--months N] [--offers QUOTES_JSON]
  wish market --type hdd|ssd --tb N [--market US|UK|AU|CA]
  wish fetch --receipt PUBLISH_JSON --config CONFIG --output NEW_DIR [--number N ...] [--approve DIGEST --password-stdin]
  wish publish --part DIR (x3) --config CLOUD_JSON --password-stdin [--state DIR [--abort-part 1|2|3]] [--approve DIGEST]
`

type wishOptions struct {
	redundant                                                             bool
	load                                                                  bool
	action, text, model, report, source, review, approval, output, offers string
	days                                                                  int
	dirs, parts, ids                                                      []string
	password                                                              bool
}

func parseWish(args []string) (wishOptions, error) {
	var o wishOptions
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprint(os.Stderr, wishUsage)
		if len(args) == 0 {
			return o, errors.New("缺少 wish 子命令")
		}
		return o, flag.ErrHelp
	}
	o.action = args[0]
	f := flag.NewFlagSet("wish "+o.action, flag.ContinueOnError)
	// flag normally echoes invalid values, which could include a pasted secret.
	f.SetOutput(io.Discard)
	f.Usage = func() { fmt.Fprint(os.Stderr, wishUsage) }
	on := func(name string, v *bool) {
		f.BoolFunc(name, name, func(value string) error {
			if *v || value != "true" {
				return errors.New("重复或无效的选项")
			}
			*v = true
			return nil
		})
	}
	str := func(name string, v *string) {
		f.Func(name, name, func(s string) error {
			if *v != "" || strings.TrimSpace(s) == "" || strings.HasPrefix(s, "-") {
				return fmt.Errorf("无效或重复的 --%s", name)
			}
			*v = s
			return nil
		})
	}
	list := func(name string, v *[]string) {
		f.Func(name, "可重复给出", func(s string) error {
			if strings.TrimSpace(s) == "" || strings.HasPrefix(s, "-") || slices.Contains(*v, s) || len(*v) >= 400 {
				return fmt.Errorf("无效或重复的 --%s", name)
			}
			*v = append(*v, s)
			return nil
		})
	}
	switch o.action {
	case "plan", "find":
		str("text", &o.text)
		str("model", &o.model)
		if o.action == "find" {
			str("report", &o.report)
			str("source", &o.source)
		}
	case "recover":
		str("source", &o.source)
		str("report", &o.report)
		str("review", &o.review)
		str("approve", &o.approval)
		list("id", &o.ids)
		str("output", &o.output)
	case "storage", "archive":
		list("dir", &o.dirs)
		on("redundant", &o.redundant)
		list("part", &o.parts)
		f.Func("days", "冷数据天数", func(s string) error {
			n, e := strconv.Atoi(s)
			if e != nil || o.days != 0 || n < 1 || n > 36500 {
				return errors.New("只能提供一个有效天数")
			}
			o.days = n
			return nil
		})
		if o.action == "storage" {
			str("text", &o.text)
			str("offers", &o.offers)
			on("load", &o.load)
		} else {
			str("approve", &o.approval)
		}
	case "verify", "restore":
		list("part", &o.parts)
		if o.action == "restore" {
			str("output", &o.output)
		}
	default:
		return o, errors.New("未知 wish 子命令")
	}
	encrypted := slices.Contains([]string{"archive", "verify", "restore"}, o.action)
	if encrypted {
		on("password-stdin", &o.password)
	}
	if err := f.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return o, err
		}
		return o, errors.New("参数无效或重复，请查阅 wish --help")
	}
	if o.approval != "" {
		if _, err := hex.DecodeString(o.approval); err != nil || len(o.approval) != 64 || strings.ToLower(o.approval) != o.approval {
			return o, errors.New("请输入本次预览提供的完整审批摘要")
		}
	}
	if (o.action == "plan" || o.action == "find") && o.text == "" ||
		(o.action == "storage" || o.action == "archive") && len(o.dirs) == 0 ||
		(o.action == "archive" || o.redundant || o.action == "storage" && len(o.parts) > 0) && len(o.parts) != 3 {
		return o, errors.New("请确认需求、来源目录及分片数量")
	}
	if f.NArg() != 0 || encrypted && (!o.password || len(o.parts) < 2 || len(o.parts) > 3) || o.action == "archive" && (o.days == 0 || o.approval == "") ||
		o.action == "restore" && o.output == "" || o.action == "find" && o.report == "" ||
		o.action == "recover" && (o.source == "" || o.output == "" || o.review == "" || o.report == "" || o.approval == "" || len(o.ids) == 0) ||
		o.text != "" && o.days > 0 {
		return o, errors.New("参数缺失或互斥，请查阅 wish --help")
	}
	return o, nil
}

func wishCommand(args []string) (any, error) {
	if len(args) > 0 {
		switch args[0] {
		case "content":
			return contentCommand(args[1:])
		case "fetch":
			return fetchCommand(args[1:])
		case "publish":
			return publishCommand(args[1:])
		case "monitor", "trend":
			return historyCommand(args)
		case "market":
			return marketCommand(args[1:])
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	o, err := parseWish(args)
	if err != nil {
		return nil, err
	}
	if o.password {
		if info, e := os.Stdin.Stat(); e != nil || info.Mode()&os.ModeCharDevice != 0 {
			return nil, errors.New("请使用受保护的密码输入管道，不要直接在终端回显密码")
		}
	}
	return o.run(ctx, os.Stdin)
}

func nonNil[T any](v *T, err error) (any, error) {
	if v == nil {
		return nil, err
	}
	return v, err
}

func (o wishOptions) run(ctx context.Context, in io.Reader) (any, error) {
	var view *wish.StorageReview
	switch o.action {
	case "plan", "find":
		p, err := wish.Build(ctx, o.text, o.model, time.Now())
		if err != nil || o.action == "plan" {
			return nonNil(p, err)
		}
		q, err := p.Query(o.source)
		if err != nil {
			return nil, err
		}
		if o.source != "" {
			return nonNil(targetrecovery.Scan(ctx, o.source, o.report, q))
		}
		review, err := targetrecovery.Find(ctx, o.report, q)
		if err == nil {
			if _, e := p.Query(review.Source); e != nil {
				return nil, e
			}
		}
		return nonNil(review, err)
	case "recover":
		review, err := loadReview(o.review, o.approval)
		if err != nil {
			return nil, err
		}
		return nonNil(targetrecovery.Recover(ctx, o.report, review.Query, o.source, o.approval, o.ids, o.output))
	case "storage", "archive":
		if o.text != "" {
			p, err := wish.Build(ctx, o.text, "", time.Now())
			if err != nil || p.Kind != "storage" && p.Kind != "archive" {
				return nil, errors.New("无法识别存储需求")
			}
			o.days = p.Days
			o.load = o.load || p.MeasureLoad
		}
		if o.days == 0 {
			o.days = 180
		}
		var err error
		required := 3
		if o.redundant {
			required = 2
		}
		view, err = wish.ReviewWithThreshold(ctx, o.dirs, o.days, o.offers, o.parts, required)
		if err == nil && o.load {
			view.Load = volumeload.Sample(ctx, view.Inventory.Directories)
		}
		if err != nil || o.action == "storage" {
			return nonNil(view, err)
		}
		if view.Approval == "" || o.approval != view.Approval {
			return nil, errors.New("审批摘要与当前清单或目标位置不一致，请重新核对")
		}
	}
	pass, err := readWishPassword(ctx, in)
	if err != nil {
		return nil, err
	}
	defer clear(pass)
	switch o.action {
	case "archive":
		receipt, err := storageplan.Archive(ctx, view.Inventory, view.Parts, pass)
		var failure *storageplan.ArchiveError
		if errors.As(err, &failure) {
			return object{
				"status": "incomplete", "stage": failure.Stage, "error": failure.Error(),
				"createdDirs": failure.CreatedDirs, "createdParts": failure.CreatedParts,
				"digest": view.Inventory.Digest, "canRetryVerify": failure.Stage == storageplan.ArchiveVerify,
			}, err
		}
		return nonNil(receipt, err)
	case "restore":
		return nonNil(storageplan.Restore(ctx, o.parts, pass, o.output))
	case "verify":
		return nonNil(storageplan.Verify(ctx, o.parts, pass))
	}
	return nil, errors.New("未知操作")
}

// Only read filters from a review file. The real report, device identity and
// candidate IDs are checked again by Recover. No stored path is executed.
func loadReview(path, approval string) (*targetrecovery.Review, error) {
	b, err := safefile.Read(path, 32<<20)
	var review targetrecovery.Review
	if err != nil || len(b) > 32<<20 || !validRPCObject(b) || !json.Valid(b) || strictJSON(b, &review) != nil || !review.Query.DeletedOnly || review.Digest != approval || !review.ValidDigest() {
		return nil, errors.New("候选清单或审批摘要无效")
	}
	return &review, nil
}

// A password provider can stall before closing its pipe. Keep SIGINT and
// SIGTERM effective even then. This one-shot CLI exits on cancellation.
// An unbuffered handoff ensures only the owner clears the secret.
func readWishPassword(ctx context.Context, in io.Reader) ([]byte, error) {
	return readSecretLine(ctx, in, 12, 1024)
}

func readSecretLine(ctx context.Context, in io.Reader, minSize, maxSize int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := make(chan []byte)
	go func() {
		b := make([]byte, maxSize+3)
		n, err := io.ReadFull(in, b)
		pass := bytes.TrimSuffix(bytes.TrimSuffix(b[:n], []byte("\n")), []byte("\r"))
		if !errors.Is(err, io.ErrUnexpectedEOF) || len(pass) < minSize || len(pass) > maxSize || bytes.ContainsAny(pass, "\n\r\x00") {
			clear(b)
			pass = nil
		}
		select {
		case result <- pass:
		case <-ctx.Done():
			clear(b)
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case pass := <-result:
		if pass == nil {
			return nil, fmt.Errorf("需要一行 %d 至 %d 字节的密码", minSize, maxSize)
		}
		return pass, nil
	}
}
