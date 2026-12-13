package surfacebatch

import (
	"errors"
	"fmt"
	"strings"
)

func indexItemLocation(output, itemDir string, i int) bool {
	base := strings.TrimRight(strings.ReplaceAll(output, `\`, "/"), "/")
	return strings.ReplaceAll(itemDir, `\`, "/") == fmt.Sprintf("%s/%03d", base, i+1)
}

// The tracker publishes the final index before its terminal heartbeat.
// While running, workers may have finished out of order and the index may
// already be newer than the task header. Only terminal states agree exactly.
func validateTaskIndex(task *TaskInfo, b *Batch) error {
	inconsistent := errors.New("批次索引与任务不一致")
	if b.Schema != "data-recovery.batch/v1" || b.Requested != task.Requested || len(b.Items) > task.Requested || b.Output != task.Output {
		return inconsistent
	}
	switch task.Status {
	case "complete", "failed", "cancelled":
		if b.Output == "" || b.Status != task.Status || b.Error != task.Error {
			return inconsistent
		}
	default:
		return nil
	}
	if task.Status != "complete" {
		return nil
	}
	if task.Error != "" || len(b.Items) != task.Requested {
		return inconsistent
	}
	for i, it := range b.Items {
		if !indexItemLocation(b.Output, it.Directory, i) || it.ID == "" || it.Source == "" {
			return inconsistent
		}
		switch it.Status {
		case "complete", "partial", "failed", "read_errors", "cancelled":
		default:
			return inconsistent
		}
		// Offline export may have succeeded for an original failed drive.
		if task.PlanSHA256 != "" && (it.Status != "complete" && it.Status != "partial" || it.Risk || it.Errors != 0 || it.Error != "") {
			return inconsistent
		}
	}
	return nil
}
