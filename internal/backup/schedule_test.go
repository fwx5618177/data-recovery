package backup

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestScheduleRejectsUnsafeDirectories(t *testing.T) {
	base := t.TempDir()
	child := filepath.Join(base, "nested")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	for _, s := range []Schedule{
		{base, base, 0, ""}, {child, base, 0, ""}, {base, child, 0, ""},
		{base, filepath.Join(base, "missing"), 0, ""}, {base, "relative", 0, ""},
		{base, other, -1, ""}, {base, other, 24, ""}, {base, other, 1, "yearly"},
		{base, other + "\n", 1, ""}, {base, other + "\u202E", 1, ""},
	} {
		if _, err := s.GenerateInstallCommand(); err == nil {
			t.Fatal("unsafe schedule", s)
		}
	}
	link := filepath.Join(t.TempDir(), "alias")
	if os.Symlink(base, link) == nil {
		if _, err := (Schedule{link, other, 2, "daily"}).GenerateInstallCommand(); err == nil {
			t.Fatal("symlink accepted")
		}
	}
}

func TestScheduleSimulatedCron(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix only")
	}
	tmp := t.TempDir()
	root := func(n string) string { return filepath.Join(tmp, n) }
	put := func(name, data string) string {
		t.Helper()
		path := root(name)
		if e := os.WriteFile(path, []byte(data), 0700); e != nil {
			t.Fatal(e)
		}
		return path
	}
	read := func(name string) string {
		t.Helper()
		b, e := os.ReadFile(root(name))
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	// Never call the actual scheduler. The shell sees only the fake command,
	// and the simulated sync program records arguments without copying data.
	scheduler := put("local-scheduler", `#!/bin/sh
if [ "$1" = "-l" ]; then
  if [ -e error ]; then echo "not authorized" >&2; exit 1; fi
  if [ ! -e table ]; then echo "crontab: no crontab for $(id -un)" >&2; exit 1; fi
  cat table
  if [ -e edit ]; then echo "# concurrent change" >> table; fi
  exit 0
fi
[ "$1" = "-" ] || exit 1
cat > table
echo write >> changes
`)
	sync := put("local-sync", `#!/bin/sh
printf '%s\n' "$@" > args
`)
	run := func(script string, want bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", script)
		cmd.Dir = tmp
		if out, e := cmd.CombinedOutput(); (e == nil) != want {
			t.Fatalf("shell failed %v (%s)", e, out)
		}
	}
	script := func(s *Schedule) string {
		t.Helper()
		v, err := cronScript(s, scheduler, sync)
		if err != nil || strings.Contains(v, "/usr/bin/crontab") || strings.Contains(v, "--delete") {
			t.Fatal("unsafe test command", err)
		}
		return v
	}
	src := root("source '$(touch unexpected)' \\% $HOME 中")
	dst := root("space; echo bad % $USER \\")
	for _, d := range []string{src, dst} {
		if e := os.Mkdir(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	s := Schedule{src, dst, 3, "weekly"}
	install := script(&s)
	uninstall := script(nil)
	run(install, true)
	first := read("table")
	if !strings.HasPrefix(first, "0 3 * * 0 ") || strings.Contains(first, "%") || !strings.Contains(first, cronMarker) {
		t.Fatal(first)
	}
	run(strings.TrimPrefix(first, "0 3 * * 0 "), true)
	if read("args") != "-rt\n--\n"+src+"/\n"+dst+"/\n" {
		t.Fatal("literal arguments changed", read("args"))
	}
	if _, e := os.Stat(root("unexpected")); !os.IsNotExist(e) {
		t.Fatal("expanded command substitution")
	}
	run(install, true)
	if read("changes") != "write\n" {
		t.Fatal("identical installation rewritten")
	}
	original := "# existing DataRecoveryBackup mentioned in a comment\n\n0 3 * * * echo 'literal $HOME %'   \n"
	put("table", original+first)
	s.HourOfDay = 4
	run(script(&s), true)
	if got := read("table"); !strings.HasPrefix(got, original+"0 4 * * 0 ") || strings.Count(got, cronMarker) != 1 {
		t.Fatal(got)
	}
	run(uninstall, true)
	if read("table") != original {
		t.Fatal("unrelated jobs changed")
	}
	run(uninstall, false)
	for _, bad := range []string{
		original + first + first,
		original + strings.Replace(first, "0 3", "0 9", 1),
		strings.TrimSuffix(original, "\n"),
		original + "# damaged\x00task\n" + first,
	} {
		put("table", bad)
		run(uninstall, false)
		run(install, false)
		if read("table") != bad {
			t.Fatal("ambiguous table overwritten")
		}
	}
	put("table", original)
	put("edit", "")
	run(install, false)
	if !strings.HasPrefix(read("table"), original+"# concurrent change") {
		t.Fatal("concurrent edit overwritten")
	}
	before := read("table")
	put("error", "")
	run(install, false)
	run(uninstall, false)
	if read("table") != before {
		t.Fatal("read error caused data loss")
	}
}

func TestScheduleWindowsActionsSimulated(t *testing.T) {
	s := Schedule{`C:\Work\It's %TEMP% $cash`, `E:\My Backup`, 20, "weekly"}
	script := windowsInstall(s)
	task := scheduledAction(t, script)
	if strings.Contains(script, "-Force") || strings.Contains(task, "/MIR") || strings.Contains(task, "/PURGE") ||
		!strings.Contains(script, "-Weekly -DaysOfWeek Sunday") || !strings.Contains(task, "/E /XJ") || !strings.Contains(task, "It''s %TEMP% $cash") {
		t.Fatal("unsafe action", script, task)
	}
	if !strings.Contains(psArg("‘smart’"), "FromBase64String") {
		t.Fatal("interpretable smart quotes")
	}
	if runtime.GOOS == "windows" {
		return
	}
	pwsh, e := exec.LookPath("pwsh")
	if e != nil {
		t.Skip("optional PowerShell not installed")
	}
	// Non-Windows host, mock every scheduler cmdlet. The task action itself
	// is parsed for syntax but never executed.
	mocks := `$ErrorActionPreference='Stop'
$PSModuleAutoLoadingPreference='None'
function Get-ScheduledTask {param($TaskPath) $script:current}
function New-ScheduledTaskAction {param($Execute,$Argument) [pscustomobject]@{Execute=$Execute;Arguments=$Argument}}
function New-ScheduledTaskTrigger {param([switch]$Daily,[switch]$Weekly,$DaysOfWeek,$At) "trigger"}
function New-ScheduledTaskSettingsSet {param([switch]$StartWhenAvailable,[switch]$AllowStartIfOnBatteries) "settings"}
function Register-ScheduledTask {param($TaskPath,$TaskName,$Description,$Action,$Trigger,$Settings) $script:current=[pscustomobject]@{TaskName=$TaskName;Description=$Description;Actions=@($Action)}}
function Unregister-ScheduledTask {param($InputObject,[switch]$Confirm) $script:current=$null}
$script:current=[pscustomobject]@{TaskName="DataRecoveryBackup";Description="other";Actions=@()}
`
	verify := mocks + "\ntry { & {\n" + script + "\n};exit 11 } catch { if ($_.Exception.Message -notlike 'A task*') {throw} }\n" +
		"try { & {\n" + windowsRemove + "\n}; exit 12 } catch { if ($_.Exception.Message -notlike 'No matching*') {throw} }\n" +
		"$script:current=$null\n" + script + "\nif (!$script:current) {exit 13}\n" + windowsRemove + "\nif ($script:current) {exit 14}\n" +
		"[void][scriptblock]::Create(" + psArg(task) + ")\n"
	cmd := exec.CommandContext(t.Context(), pwsh, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePS(verify))
	cmd.Dir = t.TempDir()
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
}
