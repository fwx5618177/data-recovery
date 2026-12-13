package importcli

import (
	"errors"
	"flag"
	"strings"

	"data-recovery/internal/surfaceimport"
)

// LogCheck is a read-only preflight for the exact local file selected by the
// operator. The embedded script checks this digest against its held handle.
func LogCheck(args []string) (any, error) {
	f := flag.NewFlagSet("surface-log-check", flag.ContinueOnError)
	format := ""
	f.Func("format", "auto / hdtune / victoria", func(value string) error {
		if format != "" || value != "hdtune" && value != "victoria" && value != "auto" {
			return errors.New("只能选择一次 auto、hdtune 或 victoria")
		}
		format = value
		return nil
	})
	if err := f.Parse(args); err != nil {
		return nil, err
	}
	if f.NArg() != 1 || strings.TrimSpace(f.Arg(0)) == "" || strings.HasPrefix(f.Arg(0), "-") {
		return nil, errors.New("surface-log-check 需要单份明确指定的本地日志")
	}
	check, err := surfaceimport.CheckLog(f.Arg(0), format)
	if err != nil {
		return nil, err
	}
	return check, nil
}
