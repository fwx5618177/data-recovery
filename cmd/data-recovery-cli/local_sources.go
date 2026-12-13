package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	appcore "data-recovery/cmd/data-recovery"
	"data-recovery/internal/disk"
	"data-recovery/internal/mtp"
	"data-recovery/internal/netfs"
	"data-recovery/internal/storageplan"
	"data-recovery/internal/volmgr"
	"data-recovery/internal/vss"
)

func localSource(ctx context.Context, a appcore.LocalTools, name string, p localArgs, secret string) (any, error) {
	src, out, dev, mode, offset := p["source"], p["output"], p["device"], p["mode"], p["offset"]
	if mode == "" {
		mode = "full"
	}
	if !slices.Contains([]string{"quick", "deep", "full"}, mode) {
		return nil, errors.New("无效的扫描模式")
	}
	if offset == "" {
		offset = "0"
	}
	if _, err := strconv.ParseUint(offset, 16, 63); err != nil {
		return nil, errors.New("无效的十六进制偏移量")
	}
	var err error
	switch name {
	case "encrypted-volumes":
		volumes, err := a.ScanEncryptedVolumes(src)
		if err == nil && slices.ContainsFunc(volumes, func(v appcore.EncryptedVolumeInfo) bool { return v.Kind == "probe-error" }) {
			err = errPartial
		}
		return volumes, err
	case "protectors":
		return a.SummarizeBitLockerProtectors(src, offset)
	case "gpt":
		return a.RecoverGPTPartitions(src)
	case "sed":
		v, err := a.QuerySEDStatus(src)
		if err == nil && (v == nil || !v.Available) {
			err = errPartial
		}
		return v, err
	case "apfs-snapshots":
		return a.ListAPFSSnapshots(src)
	case "shadows":
		return vss.ListShadows(ctx)
	case "bitlocker-scan":
		err = a.UnlockBitLockerAndScan(src, offset, secret, mode)
	case "luks-scan":
		err = a.UnlockLUKSAndScan(src, offset, secret, mode)
	case "veracrypt-scan":
		pim, e := p.number("pim", 0, 0, 100000)
		if e != nil {
			return nil, e
		}
		switch p["variant"] {
		case "normal", "":
			err = a.UnlockVeraCryptAndScanWithPIM(src, offset, secret, pim, mode)
		case "system":
			err = a.UnlockVeraCryptSystemEncryptionAndScan(src, offset, secret, pim, mode)
		case "auto":
			err = a.UnlockVeraCryptAutoAndScan(src, offset, secret, pim, mode)
		default:
			return nil, errors.New("无效的 VeraCrypt 卷类型")
		}
	case "filevault-scan":
		iter, e := p.number("iterations", 0, 1, 10000000)
		if e != nil {
			return nil, e
		}
		salt, e := hex.DecodeString(p["salt"])
		if e != nil || len(salt) > 128 {
			return nil, errors.New("无效的盐值")
		}
		if err = a.UnlockFileVaultVolume(src, p["uuid"], secret, salt, iter); err == nil {
			err = a.StartScan(src, mode)
		}
	case "parallel-scan", "raid-detect", "raid-scan":
		paths, e := p.paths("sources", name == "raid-scan")
		if e != nil {
			return nil, e
		}
		if name == "raid-detect" {
			arrays, problems := volmgr.DetectRAIDArrays(paths)
			if len(problems) > 0 {
				return arrays, errors.Join(errPartial, errors.Join(problems...))
			}
			return arrays, nil
		}
		if name == "parallel-scan" {
			return parallelFiles(ctx, p, paths, mode)
		}
		stripe, e := p.number("stripe", 0, 512, 16<<20)
		if e != nil || stripe%512 != 0 {
			return nil, errors.New("条带需为 512 的整数倍，最大 16 MiB")
		}
		err = a.StartRAIDScan(appcore.RAIDScanRequest{Level: p["level"], DiskPaths: paths, StripeBytes: int64(stripe), Mode: mode})
	case "ios-backups":
		return a.DiscoverIOSBackups()
	case "android-inspect":
		return a.InspectAndroidBackup(src)
	case "android-scan":
		err = a.StartAndroidBackupScan(src, secret)
	case "ios-scan":
		err = a.StartIOSBackupScan(src, secret)
	case "mobile-status":
		return object{"adb": a.MTPCheck(), "ptp": a.PTPCheck(), "ios": a.IOSDirectCheck()}, nil
	case "ios-devices":
		return a.IOSListDevices()
	case "mtp-devices":
		return a.MTPListDevices()
	case "ptp-devices":
		return a.PTPListDevices()
	case "android-rooted":
		return a.AndroidIsRooted(dev)
	case "android-partitions":
		return a.AndroidListPartitions(dev)
	case "ios-pair":
		return true, a.IOSPair(dev)
	case "android-image":
		parts, e := a.AndroidListPartitions(dev)
		if e != nil {
			return nil, e
		}
		pos := slices.IndexFunc(parts, func(v appcore.AndroidPartitionInfo) bool { return v.BlockNode == p["block"] })
		if pos < 0 {
			return nil, errors.New("设备未列出所指定的分区")
		}
		if parts[pos].SizeBytes <= 0 {
			return nil, errors.New("无法核实分区长度，不创建镜像")
		}
		n, e := mtp.DumpPartition(ctx, dev, p["block"], out, nil)
		if e != nil {
			return nil, e
		}
		if expected := parts[pos].SizeBytes; expected > 0 && expected != n {
			return nil, errors.New("分区镜像长度不匹配，请保留不完整镜像以供复核")
		}
		err = a.StartScan(out, mode)
	case "ios-backup", "mtp-pull", "ptp-pull":
		if name == "mtp-pull" && !strings.HasPrefix(src, "/") {
			return nil, errors.New("请输入手机上的绝对路径")
		}
		if name == "ios-backup" && (strings.Trim(dev, "0123456789abcdefABCDEF-") != "" || len(dev) > 64) {
			return nil, errors.New("无效的设备标识")
		}
		if name == "ptp-pull" && !strings.HasPrefix(dev, "usb:") {
			return nil, errors.New("请使用本机 USB 端口")
		}
		if err = createLocalDestination(out, p["parentBinding"]); err != nil {
			return nil, err
		}
		switch name {
		case "ios-backup":
			if err = mtp.TriggerIOSBackup(ctx, dev, out); err == nil {
				err = a.StartIOSBackupScan(filepath.Join(out, dev), secret)
			}
		case "mtp-pull":
			if err = mtp.PullDirectory(ctx, dev, src, out); err == nil {
				err = a.IndexDirectory(out, "adb-pull")
			}
		case "ptp-pull":
			if err = mtp.PullPTPAll(ctx, dev, out); err == nil {
				err = a.IndexDirectory(out, "local-copy")
			}
		}
	case "nas-discover":
		n, e := p.number("seconds", 3, 1, 30)
		if e != nil {
			return nil, e
		}
		return netfs.DiscoverNAS(ctx, time.Duration(n)*time.Second)
	case "smb-shares", "smb-scan", "nfs-exports", "nfs-scan":
		return localShare(a, name, p, secret)
	default:
		return nil, errors.New("不支持的本机操作")
	}
	return localResults(a, err)
}
func localResults(a appcore.LocalTools, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	result := a.GetScanResults()
	if result == nil {
		return nil, errors.New("未得到扫描结果")
	}
	if result.SkippedBytes > 0 || result.ZeroFilledBytes > 0 || len(result.Gaps) > 0 {
		err = errPartial
	}
	return object{"scan": result, "badSectors": a.GetBadSectors(), "encryptedCache": a.GetEncryptedReaderCacheStats()}, err
}

func localShare(a appcore.LocalTools, name string, p localArgs, secret string) (any, error) {
	host := p["host"]
	if len(host) > 253 || net.ParseIP(host) == nil && strings.Trim(host, ".abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return nil, errors.New("请仅指定一个 NAS 主机名或 IP 地址")
	}
	port, err := p.number("port", 0, 1, 65535)
	if err != nil {
		return nil, err
	}
	depth, err := p.number("depth", 12, 1, 64)
	if err != nil {
		return nil, err
	}
	limit, err := p.number("limit", 10000, 1, 1000000)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(name, "smb-") {
		if port == 0 {
			port = 445
		}
		if name == "smb-shares" {
			return a.SMBListShares(host, port, p["user"], secret, p["domain"])
		}
		if strings.ContainsAny(p["share"], "/\\") {
			return nil, errors.New("需要一个共享名")
		}
		return localResults(a, a.StartSMBScan(appcore.SMBScanRequestWails{Host: host, Port: port, User: p["user"], Password: secret, Domain: p["domain"], Shares: []string{p["share"]}, MaxDepth: depth, MaxFiles: limit}))
	}
	mount, err := p.number("mount-port", 0, 1, 65535)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.ParseUint(p["uid"], 10, 32)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(p["gid"], 10, 32)
	if err != nil {
		return nil, err
	}
	// #nosec G115 -- ports and identities have explicit bounds above.
	req := appcore.NFSScanRequestWails{Host: host, NFSPort: uint32(port), MountPort: uint32(mount), UID: uint32(uid), GID: uint32(gid), Exports: []string{p["export"]}, MaxDepth: depth, MaxFiles: limit}
	if name == "nfs-exports" {
		return a.NFSListExports(host, req.NFSPort, req.MountPort, req.UID, req.GID)
	}
	if !strings.HasPrefix(p["export"], "/") {
		return nil, errors.New("需要一个导出绝对路径")
	}
	return localResults(a, a.StartNFSScan(req))
}

// Reuse the regular scanner so each report has a source fingerprint and
// can subsequently be used by recover, files or wish without rescanning.
func parallelFiles(ctx context.Context, p localArgs, paths []string, mode string) (any, error) {
	jobs, err := p.number("jobs", 2, 1, 8)
	if err != nil {
		return nil, err
	}
	dir, binding, err := storageplan.PreviewDestination(p["output"])
	if err != nil {
		return nil, err
	}
	for _, path := range paths {
		if err = disk.ValidateOutputPath(path, filepath.Dir(dir)); err != nil {
			return nil, err
		}
	}
	if err = createLocalDestination(dir, binding); err != nil {
		return nil, err
	}
	rows := make([]object, len(paths))
	failures := make([]error, len(paths))
	sem := make(chan struct{}, jobs)
	var wg sync.WaitGroup
	for i, path := range paths {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return nil, ctx.Err()
		}
		wg.Go(func() {
			defer func() { <-sem }()
			output := filepath.Join(dir, fmt.Sprintf("scan-%03d.json", i+1))
			o, e := parseFileOptions("scan", []string{path, "--mode", mode, "--output", output})
			rows[i] = object{"source": path, "output": output}
			if e == nil && ctx.Err() == nil {
				e = scanOrRecover(ctx, o, rows[i])
			}
			if e != nil {
				rows[i]["error"] = e.Error()
				failures[i] = e
			}
		})
	}
	wg.Wait()
	if err = errors.Join(failures...); err != nil {
		return rows, errors.Join(errPartial, err)
	}
	return rows, nil
}
