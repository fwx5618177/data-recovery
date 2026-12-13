package main

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"

	"data-recovery/internal/windowcapture"
)

func parseHDTune(args []string) (windowcapture.HDTuneRequest, string, error) {
	var r windowcapture.HDTuneRequest
	raw, err := namedArgs(args, "exe exe-sha256 drive physical-drive serial output count interval wait-log-seconds approve", "pdf quick")
	if err != nil {
		return r, "", err
	}
	p := localArgs(raw)
	if p["drive"] == "" || p["physical-drive"] == "" || p["serial"] == "" || p["exe"] == "" || p["exe-sha256"] == "" || p["output"] == "" {
		return r, "", errors.New("请指定 HD Tune Pro 程序、摘要、软件盘号、Windows 物理盘号、序列号及输出目录")
	}
	r = windowcapture.HDTuneRequest{Executable: p["exe"], SHA256: p["exe-sha256"], Serial: p["serial"], Output: p["output"], Quick: p["quick"] != "", PDF: p["pdf"] != ""}
	for _, v := range []struct {
		key           string
		value         *int
		def, min, max int
	}{
		{"drive", &r.Drive, 0, 0, 65535}, {"physical-drive", &r.Physical, 0, 0, 65535},
		{"count", &r.Count, 1, 1, 64}, {"interval", &r.Interval, 30, 1, 3600}, {"wait-log-seconds", &r.Wait, 43200, 6, 86400},
	} {
		*v.value, err = p.number(v.key, v.def, v.min, v.max)
		if err != nil {
			return r, "", err
		}
	}
	return r, p["approve"], nil
}

func hdTuneCommand(args []string) (any, error) {
	req, approval, err := parseHDTune(args)
	if err != nil {
		return nil, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	job, err := windowcapture.RunHDTune(ctx, req, approval)
	if job == nil {
		return nil, err
	}
	return job, err
}
