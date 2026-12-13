// Package backup provides explicitly approved, non-pruning backup schedules.
package backup

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"data-recovery/internal/storageplan"
)

// Schedule runs daily or on Sundays at the selected local hour.
type Schedule struct {
	SourceDir string
	DestDir   string
	HourOfDay int
	Frequency string
}

func checkedDir(dir string) (string, error) {
	if !utf8.ValidString(dir) || !filepath.IsAbs(dir) || strings.IndexFunc(dir, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Bidi_Control) }) >= 0 {
		return "", errors.New("请选择可用的本地绝对目录，路径不能含控制字符")
	}
	dir = filepath.Clean(dir)
	if _, err := storageplan.DirectoryIdentity(dir); err != nil {
		return "", errors.New("请选择已存在且不经过链接的本地目录")
	}
	path, err := filepath.EvalSymlinks(dir)
	if err != nil || filepath.Dir(path) == path {
		return "", errors.New("不能选择根目录或无法核实的目录")
	}
	if runtime.GOOS == "windows" && strings.ContainsAny(path, `"`) {
		return "", errors.New("请勿在 Windows 目录名中使用双引号")
	}
	return path, nil
}

// Check both lexical ancestry and actual directory identities. In particular,
// paths with different spelling may refer to the same object on macOS.
func related(a, b string) (bool, error) {
	base, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	for {
		info, err := os.Stat(b)
		if err != nil {
			return false, err
		}
		if os.SameFile(base, info) {
			return true, nil
		}
		next := filepath.Dir(b)
		if next == b {
			return false, nil
		}
		b = next
	}
}

func (s Schedule) validated() (Schedule, error) {
	if s.HourOfDay < 0 || s.HourOfDay > 23 || s.Frequency != "" && s.Frequency != "daily" && s.Frequency != "weekly" {
		return s, errors.New("备份小时应为 0–23，频率应为 daily 或 weekly")
	}
	var err error
	if s.SourceDir, err = checkedDir(s.SourceDir); err != nil {
		return s, err
	}
	if s.DestDir, err = checkedDir(s.DestDir); err != nil {
		return s, err
	}
	for _, pair := range [][2]string{{s.SourceDir, s.DestDir}, {s.DestDir, s.SourceDir}} {
		if nested, e := related(pair[0], pair[1]); e != nil || nested {
			return s, errors.New("源目录与备份目录必须彼此独立，不可相同或互相包含")
		}
	}
	return s, nil
}

// GenerateInstallCommand previews the same installation used by Install.
// No scheduler is contacted until installation is explicitly requested.
func (s Schedule) GenerateInstallCommand() (string, error) {
	normalized, err := s.validated()
	if err != nil {
		return "", err
	}
	switch runtime.GOOS {
	case "linux", "darwin":
		return cronScript(&normalized, "/usr/bin/crontab", "/usr/bin/rsync")
	case "windows":
		return windowsInstall(normalized), nil
	default:
		return "", errors.New("当前系统不支持定时备份")
	}
}

// GenerateUninstallCommand never asks the OS to delete the entire crontab.
func (Schedule) GenerateUninstallCommand() (string, error) {
	switch runtime.GOOS {
	case "linux", "darwin":
		return cronScript(nil, "/usr/bin/crontab", "")
	case "windows":
		return windowsRemove, nil
	default:
		return "", errors.New("当前系统不支持定时备份")
	}
}

func (s Schedule) Install() error   { return runScript(s.GenerateInstallCommand()) }
func (s Schedule) Uninstall() error { return runScript(s.GenerateUninstallCommand()) }

func runScript(script string, err error) error {
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(script))
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", script)
	}
	hideWindow(cmd)
	if err = cmd.Run(); err != nil {
		return fmt.Errorf("备份计划未确认更新，请核对系统权限、备份工具和现有同名任务 (%w)", err)
	}
	return nil
}

func shellArg(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Cron treats a literal percent as stdin even inside shell quotes. Split it
// out before quoting so that even a preceding literal backslash is preserved.
func cronArg(s string) string {
	pieces := strings.Split(s, "%")
	for i, p := range pieces {
		pieces[i] = shellArg(p)
	}
	return strings.Join(pieces, `"$(printf '\045')"`)
}

const cronMarker = " # DataRecoveryBackup:managed:v1:"

func cronScript(s *Schedule, scheduler, sync string) (string, error) {
	check := "/usr/bin/sha256sum"
	if runtime.GOOS == "darwin" {
		check = "/usr/bin/shasum -a 256"
	}
	add := `[ "$found" = 1 ] || exit 1`
	if s != nil {
		dow := "*"
		if s.Frequency == "weekly" {
			dow = "0"
		}
		src, dst := cronArg(s.SourceDir+"/"), cronArg(s.DestDir+"/")
		line := fmt.Sprintf("0 %d * * %s [ -d %s ] && [ -d %s ] && %s -rt -- %s %s", s.HourOfDay, dow, src, dst, cronArg(sync), src, dst)
		entry := fmt.Sprintf("%s%s%x", line, cronMarker, sha256.Sum256([]byte(line)))
		if len(entry) > 996 {
			return "", errors.New("计划命令超出 cron 行长限制，请缩短目录名")
		}
		add = "[ -x " + shellArg(sync) + " ] || exit 1\nprintf '%s\\n' " + shellArg(entry) + ` >> "$tmp/new"`
	}
	// The list operation can fail for reasons other than a missing table. Only
	// the explicit no-table diagnostic is accepted as empty. Re-read immediately
	// before writing so a concurrent edit is detected rather than discarded.
	return strings.NewReplacer("@CRON@", shellArg(scheduler), "@HASH@", check, "@ADD@", add, "@MARK@", shellArg(cronMarker)).Replace(`set -eu
PATH=/usr/bin:/bin
LC_ALL=C
export PATH LC_ALL
umask 077
tmp=$(mktemp -d /tmp/dr-backup.XXXXXXXXXX)
trap 'rm -f "$tmp/old" "$tmp/new" "$tmp/check" "$tmp/err"; rmdir "$tmp"' EXIT
who=$(id -un)
read_table() {
  if @CRON@ -l > "$1" 2> "$tmp/err"; then
    [ ! -s "$tmp/err" ] || exit 1
  else
    [ "$?" -eq 1 ] && [ ! -s "$1" ] || exit 1
    case "$(cat "$tmp/err")" in
      "no crontab for $who"|"crontab: no crontab for $who") ;;
      *) exit 1 ;;
    esac
  fi
}
read_table "$tmp/old"
mark=@MARK@
found=0
while IFS= read -r line; do
  printf '%s\n' "$line" >&3
  case "$line" in
    *"$mark"*)
      body=${line%"$mark"*}
      hash=$(printf '%s' "$body" | @HASH@)
      [ "$found" = 0 ] && [ "$line" = "$body$mark${hash%% *}" ] || exit 1
      found=1 ;;
    *) printf '%s\n' "$line" ;;
  esac
done < "$tmp/old" > "$tmp/new" 3> "$tmp/check"
# Refuse truncated reads, dropped NULs and missing final newlines.
cmp -s "$tmp/old" "$tmp/check" || exit 1
@ADD@
if cmp -s "$tmp/old" "$tmp/new"; then exit 0; fi
read_table "$tmp/check"
cmp -s "$tmp/old" "$tmp/check" || exit 1
@CRON@ - < "$tmp/new"`), nil
}

func encodePS(s string) string {
	units := utf16.Encode([]rune(s))
	b := make([]byte, len(units)*2)
	for i, c := range units {
		binary.LittleEndian.PutUint16(b[i*2:], c)
	}
	return base64.StdEncoding.EncodeToString(b)
}

// Use a single-quoted PowerShell literal for ordinary paths. Smart quotes
// also delimit PowerShell strings, so decode those values as data instead.
func psArg(s string) string {
	if strings.ContainsAny(s, "‘’‚‛“”„‟") {
		return "([Text.Encoding]::Unicode.GetString([Convert]::FromBase64String('" + encodePS(s) + "')))"
	}
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func buildWindowsRegisterTaskPS(srcDir, dstDir string, hour int) string {
	return windowsInstall(Schedule{SourceDir: srcDir, DestDir: dstDir, HourOfDay: hour})
}

const taskMarker = "[DataRecoveryBackup:managed:v1]"
const windowsHeader = `$ErrorActionPreference='Stop'
$name='DataRecoveryBackup'
$existing=@(Get-ScheduledTask -TaskPath '\' | Where-Object { $_.TaskName -eq $name })
`

func windowsInstall(s Schedule) string {
	trigger := "-Daily"
	desc := buildScheduledTaskDescription(s.SourceDir, s.DestDir, s.HourOfDay)
	if s.Frequency == "weekly" {
		trigger = "-Weekly -DaysOfWeek Sunday"
		desc = strings.Replace(desc, "每天", "每周日", 1)
	}
	// Task Scheduler expands environment variables inside an action. Encode
	// the exact path arguments in the child command so %VAR% stays literal.
	run := fmt.Sprintf(`$ErrorActionPreference='Stop'
$src=%s
$dst=%s
if (!(Test-Path -LiteralPath $src -PathType Container) -or !(Test-Path -LiteralPath $dst -PathType Container)) {exit 8}
& "$env:SystemRoot\System32\robocopy.exe" $src $dst /E /XJ /SL /R:2 /W:5
if ($LASTEXITCODE -ge 8) {exit $LASTEXITCODE}
exit 0`, psArg(s.SourceDir), psArg(s.DestDir))
	return windowsHeader + fmt.Sprintf(`if ($existing.Count -ne 0) {throw 'A task with this name already exists'}
$Action = New-ScheduledTaskAction -Execute "$PSHOME\powershell.exe" -Argument '-NoProfile -NonInteractive -EncodedCommand %s'
$Trigger = New-ScheduledTaskTrigger %s -At '%02d:00'
$Settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -AllowStartIfOnBatteries
Register-ScheduledTask -TaskPath '\' -TaskName $name -Description %s -Action $Action -Trigger $Trigger -Settings $Settings | Out-Null`, encodePS(run), trigger, s.HourOfDay, psArg(desc))
}

func buildScheduledTaskDescription(srcDir, dstDir string, hour int) string {
	return fmt.Sprintf("%s 由数据恢复大师 (DataRecoveryMaster) 创建。\n每天 %02d:00 使用 robocopy 更新同名文件，保留目标中的其他文件。\n源目录 %s\n目标目录 %s\n可在应用中取消此任务 (Unregister-ScheduledTask)。", taskMarker, hour, srcDir, dstDir)
}

const windowsRemove = windowsHeader + `if ($existing.Count -ne 1 -or !$existing[0].Description.StartsWith('[DataRecoveryBackup:managed:v1] ') -or $existing[0].Actions.Count -ne 1 -or $existing[0].Actions[0].Arguments -notlike '-NoProfile -NonInteractive -EncodedCommand *') {throw 'No matching managed task'}
Unregister-ScheduledTask -InputObject $existing[0] -Confirm:$false`
