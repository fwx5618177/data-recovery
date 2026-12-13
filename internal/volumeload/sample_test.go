package volumeload

import (
	"context"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestSameDeviceSampledOnce(t *testing.T) {
	var n atomic.Int32
	results := sample(t.Context(), []string{"a", "b", "c"}, func(_ context.Context, dir string) (source, error) {
		if dir == "b" {
			return source{}, errUnavailable
		}
		return source{key: "dev1", device: "One", scope: "volume", measure: func(context.Context) (Reading, error) {
			n.Add(1)
			return measured(3000, 20, nil, time.Second)
		}}, nil
	})
	if len(results) != 3 || n.Load() != 1 || results[1].Available || results[1].Reason == "" || results[1].TotalBps != nil {
		t.Fatal(n.Load(), results)
	}
	for _, idx := range []int{0, 2} {
		v := results[idx]
		if !v.Available || v.Device != "One" || v.Directory != []string{"a", "b", "c"}[idx] || v.BusyPercent != nil || *v.TotalBps != 3020 || v.IntervalMs != 1000 {
			t.Fatal(v)
		}
	}
}

func TestSampleCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop := make(chan struct{})
	defer close(stop)
	dirs := []string{"ignored"}
	got := sample(ctx, dirs, func(context.Context, string) (source, error) {
		cancel()
		<-stop
		return source{}, errUnavailable
	})
	if len(got) != 1 || got[0].Available || got[0].Reason == "" {
		t.Fatal(got)
	}
	dirs[0] = "reused"
	if waitInterval(ctx) == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSampleRejectsUnscopedDirectories(t *testing.T) {
	for _, v := range Sample(t.Context(), []string{"", "relative", "//share/path", `\\server\share`}) {
		if v.Available || v.Reason == "" {
			t.Fatal(v)
		}
	}
}

func TestLinuxBlockDeltas(t *testing.T) {
	const old = "100 100 1000 0 0 0 2000 0 0 200 0"
	r, err := linuxRates(old, "110 100 2024 0 0 0 6000 0 0 1200 0", 2*time.Second)
	if err != nil || *r.ReadBps != 262144 || *r.WriteBps != 1024000 || *r.BusyPercent != 50 || *r.TotalBps != 1286144 {
		t.Fatal(r, err)
	}
	for _, line := range []string{"malformed", "100 100 100 0 0 0 2000 0 0 300 0", "100 100 1000 0 0 0 NaN 0 0 300 0"} {
		if _, e := linuxRates(old, line, time.Second); e == nil {
			t.Fatal("accepted", line)
		}
	}
	for path, bus := range map[string]string{"/devices/usb1/test": "USB", "/devices/pci/nvme/nvme0": "NVMe", "/devices/mmc_host/other": "MMC", "/devices/virtual/block/dm-1": ""} {
		if linuxBus(path) != bus {
			t.Fatal(path)
		}
	}
}

func TestDarwinCurrentDeviceOnly(t *testing.T) {
	const captured = "    disk8\n  KB/t  tps  MB/s\n  32.0  50   1.50\n  64.0   10   0.75\n"
	r, err := darwinRate(captured, "disk8")
	if err != nil || *r.TotalBps != 786432 || r.ReadBps != nil || r.BusyPercent != nil {
		t.Fatal(err, r)
	}
	for _, bad := range []string{captured, "disk7 KB/t tps MB/s 123 1 0.5", "disk7 KB/t tps MB/s 123 1 0.5 120 2 NaN"} {
		if _, e := darwinRate(bad, "disk7"); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestInvalidRates(t *testing.T) {
	for _, bad := range []float64{-1, math.Inf(1), math.NaN()} {
		if _, e := measured(bad, 10, nil, interval); e == nil {
			t.Fatal(bad)
		}
		v, e := measured(0, 0, &bad, interval)
		if e != nil || v.BusyPercent != nil || *v.ReadBps != 0 {
			t.Fatal(v, e)
		}
	}
}
