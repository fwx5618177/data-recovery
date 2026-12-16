package validator

import (
	"data-recovery/internal/imagefile"
	"data-recovery/internal/types"
)

// RepairOutcome is a separate candidate. Coverage is measured only when the
// number of decoded MCUs is known. Zero means no coverage estimate.
type RepairOutcome struct {
	Repaired      bool
	RepairedBytes []byte
	Strategy      string
	Coverage      float64
	HumanReadable string
}

// RepairJPEGFromOffset is for contiguous candidates only.
func (v *Validator) RepairJPEGFromOffset(file *types.RecoveredFile) RepairOutcome {
	if file == nil || file.Offset < 0 || file.Size <= 0 || file.Size > imagefile.MaxPhotoBytes {
		return RepairOutcome{}
	}
	data, err := v.readAt(file.Offset, int(file.Size))
	if err != nil {
		return RepairOutcome{HumanReadable: err.Error()}
	}
	return SalvageJPEG(data)
}
