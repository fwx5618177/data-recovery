package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"

	appcore "data-recovery/cmd/data-recovery"
	"data-recovery/internal/backup"
	"data-recovery/internal/desktoptools"
	"data-recovery/internal/imagefile"
	"data-recovery/internal/ocr"
	"data-recovery/internal/recovery"
	"data-recovery/internal/storageplan"
)

// The same declarations drive discovery, help, validation and approval.
// Values never come from a document, MCP tool call or model output.
type localSpec struct {
	name, flags string
	review      bool
}

var localSpecs = []localSpec{
	{"system", "", false},
	{"surface-plan", "--dir DIR", false},
	{"surface-history", "--dir DIR", false},
	{"surface-locations", "", false},
	{"surface-illustrated", "--source RESULT_JSON --screenshots JSON_ARRAY --dir PARENT [--pdf]", false},
	{"surface-result", "--source FILE", false},
	{"surface-checkpoint", "--source FILE", false},
	{"space", "--path DIR", false},
	{"validate-output", "--source SOURCE --output DIR", false},
	{"diagnostics", "--output NEW_DIR", true},
	{"update-check", "", true},
	{"install-tool", "--tool adb|tesseract", true},
	{"update-pending", "", false},
	{"photo-repair", "--image FILE --output NEW_DIR", true},
	{"duplicates", "--dir DIR [--distance 1..64]", false},
	{"nsrl", "--database FILE --sha256 HEX", false},
	{"virustotal", "--sha256 HEX", true},
	{"ocr-status", "", false},
	{"ocr-languages", "", false},
	{"ocr-download", "--lang CODE", true},
	{"ocr-remove", "--lang CODE", true},
	{"ocr-image", "--image FILE [--lang CODES]", false},
	{"ocr-search", "--images JSON_ARRAY --term TEXT [--lang CODES]", false},
	{"ocr-directory", "--dir DIR --term TEXT [--lang CODES]", false},
	{"backup-plan", "--source DIR --output DIR --hour 0..23", false},
	{"backup-schedule", "--source DIR --output DIR --hour 0..23", true},
	{"backup-unschedule", "", true},
	{"cloud-roots", "", false},
	{"cloud-backups", "", false},
	{"ios-backups", "", false},
	{"ios-scan", "--source DIR [--password-stdin] [--session]", false},
	{"android-inspect", "--source FILE", false},
	{"android-scan", "--source FILE [--password-stdin] [--session]", false},
	{"mobile-status", "", false},
	{"ios-devices", "", true},
	{"ios-pair", "--device UDID", true},
	{"ios-backup", "--device UDID --output NEW_DIR [--password-stdin] [--session]", true},
	{"mtp-devices", "", true},
	{"mtp-pull", "--device SERIAL --source DEVICE_DIR --output NEW_DIR [--session]", true},
	{"android-rooted", "--device SERIAL", true},
	{"android-partitions", "--device SERIAL", true},
	{"android-image", "--device SERIAL --block NODE --output NEW_IMAGE [--mode MODE] [--session]", true},
	{"ptp-devices", "", true},
	{"ptp-pull", "--device PORT --output NEW_DIR [--session]", true},
	{"mount-advice", "--url URL", false},
	{"mounted-images", "", true},
	{"nas-discover", "[--seconds 1..30]", true},
	{"smb-shares", "--host HOST --user USER [--domain DOMAIN] [--port PORT] [--password-stdin]", true},
	{"smb-scan", "--host HOST --user USER --share SHARE [--domain DOMAIN] [--port PORT] [--password-stdin] [--depth N] [--limit N] [--session]", true},
	{"nfs-exports", "--host HOST --uid UID --gid GID [--port PORT] [--mount-port PORT]", true},
	{"nfs-scan", "--host HOST --uid UID --gid GID --export PATH [--port PORT] [--mount-port PORT] [--depth N] [--limit N] [--session]", true},
	{"encrypted-volumes", "--source SOURCE", false},
	{"protectors", "--source SOURCE [--offset HEX]", false},
	{"gpt", "--source SOURCE", false},
	{"sed", "--source DEVICE", false},
	{"apfs-snapshots", "--source SOURCE", false},
	{"shadows", "", false},
	{"raid-detect", "--sources JSON_ARRAY", false},
	{"raid-scan", "--sources JSON_ARRAY --level raid0|raid1|raid5 --stripe BYTES [--mode MODE] [--session]", false},
	{"parallel-scan", "--sources JSON_ARRAY --output NEW_DIR [--jobs 1..8] [--mode MODE]", false},
	{"bitlocker-scan", "--source SOURCE --password-stdin [--offset HEX] [--mode MODE] [--session]", false},
	{"luks-scan", "--source SOURCE --password-stdin [--offset HEX] [--mode MODE] [--session]", false},
	{"veracrypt-scan", "--source SOURCE --password-stdin [--offset HEX] [--pim N] [--variant normal|system|auto] [--mode MODE] [--session]", false},
	{"filevault-scan", "--source SOURCE --uuid UUID --salt HEX --iterations N --password-stdin [--mode MODE] [--session]", false},
}

func localCommands() (names []string, usage string) {
	var b strings.Builder
	for _, s := range localSpecs {
		names = append(names, s.name)
		fmt.Fprintf(&b, "  local %s %s", s.name, s.flags)
		if s.review {
			b.WriteString(" [--approve DIGEST]")
		}
		b.WriteByte('\n')
	}
	return names, b.String()
}

var localNames, localUsage = localCommands()

type localArgs map[string]string

func (spec localSpec) parse(args []string) (localArgs, error) {
	var values, switches, required []string
	for _, decl := range strings.Fields(spec.flags) {
		if !strings.HasPrefix(strings.TrimLeft(decl, "["), "--") {
			continue
		}
		k := strings.Trim(decl, "[]-")
		if decl[0] != '[' {
			required = append(required, k)
		}
		if k == "password-stdin" || k == "session" || k == "pdf" {
			switches = append(switches, k)
		} else {
			values = append(values, k)
		}
	}
	if spec.review {
		values = append(values, "approve")
	}
	p, err := namedArgs(args, strings.Join(values, " "), strings.Join(switches, " "))
	if err != nil {
		return nil, err
	}
	for _, k := range required {
		if p[k] == "" {
			return nil, fmt.Errorf("local %s 需要 --%s", spec.name, k)
		}
	}
	for _, v := range p {
		if len(v) > 65536 || strings.ContainsAny(v, "\r\n\x00") {
			return nil, errors.New("无效的参数值")
		}
	}
	return p, nil
}

func (p localArgs) number(key string, defaultValue, low, high int) (int, error) {
	if p[key] == "" {
		return defaultValue, nil
	}
	n, err := strconv.Atoi(p[key])
	if err != nil || n < low || n > high {
		return 0, fmt.Errorf("--%s 需要 %d 到 %d 的整数", key, low, high)
	}
	return n, nil
}

func (p localArgs) paths(key string, gaps bool) ([]string, error) {
	var paths []string
	if json.Unmarshal([]byte(p[key]), &paths) != nil || len(paths) < 1 || len(paths) > 64 {
		return nil, errors.New("请用 JSON 字符串数组列出 1–64 个路径")
	}
	seen := map[string]bool{}
	for _, path := range paths {
		if gaps && path == "" {
			continue
		}
		if strings.TrimSpace(path) == "" || strings.ContainsAny(path, "\r\n\x00") || seen[path] {
			return nil, errors.New("空路径、非法路径或重复路径")
		}
		seen[path] = true
	}
	return paths, nil
}

func localCommand(args []string) (any, error) {
	if len(args) == 0 {
		return nil, errors.New("请指定 local 子命令")
	}
	index := slices.Index(localNames, args[0])
	if index < 0 {
		return nil, errors.New("未知的 local 子命令")
	}
	spec := localSpecs[index]
	p, err := spec.parse(args[1:])
	if err != nil {
		return nil, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runLocal(ctx, spec, p, os.Stdin)
}

func runLocal(ctx context.Context, spec localSpec, p localArgs, in io.Reader) (any, error) {
	return runLocalIO(ctx, spec, p, in, os.Stdout)
}

func runLocalIO(ctx context.Context, spec localSpec, p localArgs, in io.Reader, out io.Writer) (any, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	a := appcore.NewLocalTools(ctx)
	defer a.Close()
	name := spec.name
	result := object{"schema": "data-recovery.local/v1", "action": name}
	if spec.review {
		switch name {
		case "photo-repair", "diagnostics", "mtp-pull", "ptp-pull", "ios-backup":
			dir, binding, err := storageplan.PreviewDestination(p["output"])
			if err != nil {
				return nil, err
			}
			p["output"], p["parentBinding"] = dir, binding
		}
		approval := p["approve"]
		delete(p, "approve")
		cwd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		plan := object{"action": name, "options": p, "cwd": cwd, "version": a.GetAppVersion(), "schema": "data-recovery.local-plan/v1"}
		var photo []byte
		if name == "photo-repair" {
			photo, err = imagefile.ReadPhoto(ctx, p["image"])
			if err != nil {
				return nil, err
			}
			defer clear(photo)
			plan["sourceSha256"] = fmt.Sprintf("%x", sha256.Sum256(photo))
		}
		var installation *desktoptools.InstallPlan
		if name == "install-tool" {
			installation, err = desktoptools.Plan(p["tool"])
			if err != nil {
				return nil, err
			}
			plan["install"] = installation
		}
		if name == "backup-schedule" {
			cmd, err := backupPreview(a, p)
			if err != nil {
				return nil, err
			}
			plan["install"] = cmd
		}
		if name == "backup-unschedule" {
			cmd, err := (backup.Schedule{}).GenerateUninstallCommand()
			if err != nil {
				return nil, err
			}
			plan["uninstall"] = cmd
		}
		raw, err := json.Marshal(plan)
		if err != nil {
			return nil, err
		}
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		if approval == "" {
			result["plan"], result["approval"], result["status"] = plan, digest, "preview"
			return result, nil
		}
		if approval != digest {
			return nil, errors.New("操作与审核过的参数或工作目录不一致，请重新预览")
		}
		if name == "photo-repair" {
			if err := createLocalDestination(p["output"], p["parentBinding"]); err != nil {
				return nil, err
			}
			im, err := recovery.RepairImageSnapshot(ctx, photo, p["image"], p["output"])
			if err != nil {
				return nil, err
			}
			result["result"], result["sourceSha256"] = im, plan["sourceSha256"]
			if im.Status != "decoded" && im.Status != "repaired" {
				result["status"] = "partial"
				return result, errPartial
			}
			result["status"] = "complete"
			return result, nil
		}
		if installation != nil {
			if err = desktoptools.InstallChecked(ctx, p["tool"], installation.Digest); err != nil {
				return nil, err
			}
			result["status"], result["result"] = "complete", installation
			return result, nil
		}
	}
	var lines *bufio.Reader
	if p["session"] != "" {
		lines = bufio.NewReaderSize(in, sessionLineLimit)
	}
	secret := ""
	if p["password-stdin"] != "" {
		var b []byte
		var err error
		if lines != nil {
			b, err = sessionPassword(ctx, lines)
		} else {
			b, err = readSecretLine(ctx, in, 1, 4096)
		}
		if err != nil {
			return nil, err
		}
		secret = string(b)
		clear(b)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	value, err := dispatchLocal(ctx, a, name, p, secret)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if lines != nil && (err == nil || errors.Is(err, errPartial) && value != nil) {
		return serveLocalScan(ctx, a, name, p, lines, out, value, err)
	}
	if err != nil {
		if secret != "" && !errors.Is(err, errPartial) {
			err = errors.New(strings.ReplaceAll(err.Error(), secret, "[redacted]"))
		}
		if errors.Is(err, errPartial) {
			result["status"], result["result"], result["error"] = "partial", value, err.Error()
			return result, err
		}
		return nil, err
	}
	result["status"], result["result"] = "complete", value
	return result, nil
}

func backupPreview(a appcore.LocalTools, p localArgs) (string, error) {
	hour, err := p.number("hour", 0, 0, 23)
	if err != nil {
		return "", err
	}
	return a.BackupInstallCommand(p["source"], p["output"], hour)
}

func dispatchLocal(ctx context.Context, a appcore.LocalTools, name string, p localArgs, secret string) (any, error) {
	src, out := p["source"], p["output"]
	switch name {
	case "surface-locations":
		return a.SurfaceReportLocations(), nil
	case "surface-history":
		return a.ListSurfaceHistory(p["dir"])
	case "surface-illustrated":
		files, err := p.paths("screenshots", false)
		if err != nil {
			return nil, err
		}
		return a.ExportIllustrated(src, p["dir"], p["pdf"] != "", files)
	case "surface-plan":
		return a.LoadSurfaceBatchPlan(p["dir"])
	case "surface-checkpoint":
		return a.LoadSurfaceCheckpoint(src)
	case "surface-result":
		return a.LoadSurfaceReport(src)
	case "system":
		return object{"version": a.GetAppVersion(), "admin": a.IsAdmin(), "platform": a.Platform()}, nil
	case "space":
		space, err := a.GetFreeSpace(p["path"])
		if err != nil {
			return nil, err
		}
		return object{"space": space, "systemDrive": a.IsSystemDrive(p["path"])}, nil
	case "validate-output":
		return true, validateLocalDestination(src, out)
	case "diagnostics":
		if err := createLocalDestination(out, p["parentBinding"]); err != nil {
			return nil, err
		}
		return a.ExportDiagnosticBundle(out, "")
	case "update-check":
		return a.CheckForUpdate()
	case "update-pending":
		return a.GetPendingUpdate()
	case "duplicates":
		n, err := p.number("distance", 5, 1, 64)
		if err != nil {
			return nil, err
		}
		if e := checkLocalDirectory(p["dir"]); e != nil {
			return nil, errors.New("需要可读目录")
		}
		return a.FindDuplicateImages(p["dir"], n)
	case "nsrl", "virustotal":
		hash, err := hex.DecodeString(p["sha256"])
		if err != nil || len(hash) != 32 {
			return nil, errors.New("需要 SHA-256 摘要")
		}
		if name == "virustotal" {
			token := os.Getenv("DR_VT_API_KEY")
			if len(token) != 64 {
				return nil, errors.New("需要 DR_VT_API_KEY")
			}
			return a.LookupVirusTotal(p["sha256"], token)
		}
		n, err := a.LoadNSRLDatabase(p["database"])
		if err != nil {
			return nil, err
		}
		return object{"knownBenign": a.IsKnownBenign(p["sha256"]), "entries": n}, nil
	case "backup-plan":
		return backupPreview(a, p)
	case "backup-schedule":
		hour, err := p.number("hour", 0, 0, 23)
		if err != nil {
			return nil, err
		}
		return true, a.ScheduleBackup(src, out, hour)
	case "backup-unschedule":
		return true, a.UnscheduleBackup()
	case "ocr-status":
		return a.OCRStatus(), nil
	case "ocr-languages":
		return a.OCRListLanguages()
	case "ocr-download", "ocr-remove", "ocr-image", "ocr-search", "ocr-directory":
		langs := []string{}
		if p["lang"] != "" {
			langs = strings.Split(p["lang"], "+")
		}
		for _, l := range langs {
			if len(l) < 2 || len(l) > 32 || strings.Trim(l, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "" {
				return nil, errors.New("无效的语言代码")
			}
		}
		switch name {
		case "ocr-download":
			return true, a.OCRDownloadLanguage(p["lang"])
		case "ocr-remove":
			return true, a.OCRDeleteLanguage(p["lang"])
		case "ocr-image":
			return ocr.RecognizeContext(ctx, p["image"], langs)
		case "ocr-directory":
			if !ocr.IsAvailable() {
				return nil, ocr.ErrTesseractNotInstalled
			}
			return localOCRDirectory(ctx, p["dir"], p["term"], langs)
		default:
			paths, err := p.paths("images", false)
			if err != nil {
				return nil, err
			}
			hits := []string{}
			for _, path := range paths {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				text, err := ocr.RecognizeContext(ctx, path, langs)
				if err != nil {
					return nil, err
				}
				if strings.Contains(strings.ToLower(text), strings.ToLower(p["term"])) {
					hits = append(hits, path)
				}
			}
			return hits, nil
		}
	case "cloud-roots":
		return a.DiscoverCloudSyncRoots(), nil
	case "cloud-backups":
		return a.ScanCloudForBackups(), nil
	case "mount-advice":
		advice := a.SuggestNetworkMount(p["url"])
		if len(advice) == 0 {
			return nil, errors.New("无效或不支持的网络卷 URL")
		}
		return advice, nil
	case "mounted-images":
		return a.FindMountedRemoteImages(), nil
	}
	return localSource(ctx, a, name, p, secret)
}
