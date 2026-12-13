package surface

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// VerifyInterruptedLog covers the interval between writing an anomaly and
// publishing progress.json. Check only the explicitly selected round's log,
// never a path from a saved record. The caller holds the directory lock.
func (r *Result) VerifyInterruptedLog(checkpoint string) error {
	const maxLog = 64 << 20
	unsafe := errors.New("异常中断后发现读错或无法核实异常日志，请人工核对")
	if r.Errors > 0 || r.Pass < 1 || r.Pass > 5 {
		return unsafe
	}
	name := "anomalies.jsonl"
	if r.Pass > 1 {
		name = fmt.Sprintf("pass-%02d-%s", r.Pass, name)
	}
	dir, err := os.OpenRoot(filepath.Dir(checkpoint))
	if err != nil {
		return unsafe
	}
	defer dir.Close()
	fi, err := dir.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxLog {
		return unsafe
	}
	f, err := dir.Open(name)
	if err != nil {
		return unsafe
	}
	defer f.Close()
	buf := bufio.NewScanner(io.LimitReader(f, maxLog+1))
	for buf.Scan() {
		var a Anomaly
		if json.Unmarshal(buf.Bytes(), &a) != nil || a.Error != "" || a.Requested <= 0 || a.ReadBytes != a.Requested {
			return unsafe
		}
	}
	end, err := f.Stat()
	if buf.Err() != nil || err != nil || !os.SameFile(fi, end) || fi.Size() != end.Size() {
		return unsafe
	}
	return nil
}
