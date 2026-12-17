package main

import (
	"runtime"
	"slices"
	"strings"

	"data-recovery/internal/cloudpublish"
	"data-recovery/internal/surface"
)

var commandNames = []string{
	"drives", "smart", "surface", "surface-report", "surface-capture", "surface-hdtune", "local", "files", "surface-import", "surface-log-check", "surface-verify", "surface-audit",
	"wish", "grade", "grade-calibrate", "compare", "task-start", "task-wait", "task-list",
	"task-status", "task-pause", "task-resume", "task-cancel", "scan", "scan-resume", "recover",
	"scan-and-recover", "clone", "usn-list", "bitlocker-detect", "mcp", "evidence", "evidence-verify", "capabilities", "update",
}
var wishNames = []string{
	"plan", "find", "content", "recover", "storage", "monitor", "trend", "market", "archive", "verify", "restore", "publish", "fetch",
}

func cliCapabilities() object {
	tools := mcpTools()
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool["name"].(string))
	}
	var approvals, sessions []string
	for _, s := range localSpecs {
		if strings.Contains(s.flags, "[--session]") {
			sessions = append(sessions, s.name)
		}
		if s.review {
			approvals = append(approvals, s.name)
		}
	}
	return object{
		"update": updateNames,
		"desktopOnly": object{
			"ui":              []string{"ConfirmExit", "MinimizeWindow", "SelectDirectory", "SelectFile", "SelectImageFile", "SelectImageSavePath", "SelectOutputDir", "SelectAndroidBackup", "OpenFolder", "ShowInFolder", "OpenSurfaceReport", "OpenArchivedSurfaceImport"},
			"localManagement": []string{"ApplyIdleUpdate", "GetUpdateStatus", "GetUpdatePauseReason", "SetUpdateSettings", "RollbackUpdate", "ConfirmUpdateHealth", "DownloadUpdate", "ApplyPendingUpdate", "CancelPendingUpdate", "RequestAdminElevation", "OpenDiskPermissionSettings", "DiscardSession", "DeleteFile", "UnlockBitLockerWithMemoryImage"},
		},
		"localRequiresApproval": approvals,
		"localSessions":         sessions, "sessionSchema": localSessionSchema,
		"schema": "data-recovery.cli/v1", "commands": commandNames, "wish": wishNames, "local": localNames, "files": filesNames,
		"modes": []string{"quick", "full", "random", "deep"}, "policy": surface.Policy{}.Effective(),
		"grades": gradeLevels, "batchResume": true, "mcpTools": len(names), "mcpToolNames": names,
		"archive":       object{"parts": 3, "requiredParts": []int{2, 3}, "defaultRequiredParts": 3, "protocols": []string{"webdav", "s3"}, "s3SinglePutMaxBytes": int64(4) << 30, "s3MaxPartBytes": int64(cloudpublish.S3MaxObjectBytes), "s3Multipart": true},
		"windowCapture": object{"windows": runtime.GOOS == "windows", "requires": "PowerShell 7.2+", "approval": true, "maxCount": 64, "launch": true, "importLog": true, "waitForNewLog": true, "finalFrame": true, "logCheck": true, "hdTuneProErrorScan": runtime.GOOS == "windows", "verifyCapture": true, "pdf": true},
		"marketplaces":  []string{"EBAY_US", "EBAY_GB", "EBAY_AU", "EBAY_CA"},
	}
}

// Help is side-effect free, including commands whose sole argument could be
// interpreted as a real path (for example task-pause or evidence-verify).
func commandHelp(name string, args []string) (string, bool) {
	if !slices.Contains(commandNames, name) || len(args) == 0 {
		return "", false
	}
	opt := args[len(args)-1]
	if opt != "-h" && opt != "--help" {
		return "", false
	}
	var usage string
	var names []string
	switch name {
	case "update":
		usage, names = updateUsage, updateNames
	case "files":
		usage, names = filesUsage, filesNames
	case "local":
		usage, names = localUsage, localNames
	case "wish":
		usage, names = wishUsage, wishNames
	}
	if len(args) == 1 {
		if usage != "" {
			return usage, true
		}
		if name == "surface-capture" || name == "surface-hdtune" {
			var help strings.Builder
			for _, line := range strings.Split(extraUsage(), "\n") {
				if strings.HasPrefix(line, "  "+name+" ") {
					help.WriteString(line + "\n")
				}
			}
			return help.String(), true
		}
		return cliUsage + extraUsage(), true
	}
	if len(args) == 2 && slices.Contains(names, args[0]) {
		for _, line := range strings.Split(usage, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line)+" ", name+" "+args[0]+" ") {
				return "data-recovery-cli " + strings.TrimSpace(line) + "\n", true
			}
		}
	}
	return "", false
}
