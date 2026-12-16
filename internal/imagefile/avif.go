//go:build !windows || nodynamic

package imagefile

// Release builds always use nodynamic, including on Windows where the
// system DLL search path must never select a codec beside recovered files.
import _ "github.com/gen2brain/avif"

const avifEnabled = true
