import { describe, expect, it } from 'vitest'
import {
  chooseScanMode,
  adaptSmartHealth,
  extractDriveShortCode,
  formatDriveCapacity,
  formatDriveLabel,
  partitionDrives,
} from './drive-adapters'

describe('drive-adapters', () => {
  it('partitions logical, physical, and dev-placeholder drives cleanly', () => {
    const res = partitionDrives([
      { path: 'C:\\', name: 'OS', driveType: 'logical' },
      { path: '/dev/disk0', name: 'Apple SSD', driveType: 'physical' },
      { path: '/dev/mock0', name: 'Placeholder', driveType: 'dev-placeholder' },
      { path: '/Volumes/Data', name: 'Data' },
    ])
    expect(res.logical).toHaveLength(2)
    expect(res.physical).toHaveLength(1)
    expect(res.placeholders).toHaveLength(1)
  })

  it('extracts concise short codes across Windows, macOS, and Linux device paths', () => {
    expect(extractDriveShortCode({ path: 'C:\\' })).toBe('C:/')
    expect(extractDriveShortCode({ path: '\\\\.\\PhysicalDrive2' })).toBe('磁盘 2')
    expect(extractDriveShortCode({ path: '/dev/rdisk2s1' })).toBe('rdisk2s1')
    expect(extractDriveShortCode({ path: '/dev/nvme0n1p2' })).toBe('nvme0n1p2')
    expect(extractDriveShortCode({ path: '', name: 'My Backup' })).toBe('My Backup')
  })

  it('keeps Windows drive identities visible when names are missing or shared', () => {
    expect(formatDriveLabel({ path: '\\\\.\\c:' }, 'zh')).toBe('C:')
    expect(formatDriveLabel({ path: 'D:\\', name: '数据' }, 'zh')).toBe('数据 (D:)')
    expect(formatDriveLabel({ path: '\\\\.\\E:', name: '数据 (E:)' }, 'zh')).toBe('数据 (E:)')
    expect(formatDriveLabel({ path: '\\\\.\\PhysicalDrive0' }, 'zh')).toBe('物理磁盘 0')
    expect(
      formatDriveLabel({ path: '\\\\.\\PhysicalDrive10', name: '物理磁盘 10 · SSD (SATA)' }, 'en'),
    ).toBe('Physical Disk 10 · SSD (SATA)')
  })

  it('preserves Unix device paths and does not shorten image file paths', () => {
    expect(formatDriveLabel({ path: '/dev/sdb', name: 'USB' }, 'zh')).toBe('/dev/sdb · USB')
    expect(formatDriveLabel({ path: '/dev/disk2' }, 'en')).toBe('/dev/disk2')
    const path = 'D:\\images\\PhysicalDrive2.img'
    expect(formatDriveLabel({ path }, 'zh')).toBe(path)
  })

  it('formats drive capacity preferring backend sizeHuman and falling back to bytes', () => {
    expect(formatDriveCapacity({ path: 'C:\\', sizeHuman: '500 GB', size: 123 })).toBe('500 GB')
    expect(formatDriveCapacity({ path: 'D:\\', size: 1024 * 1024 * 1024 })).toContain('1')
    expect(formatDriveCapacity({ path: 'E:\\' })).toBe('需授权读取')
    expect(formatDriveCapacity({ path: '/dev/disk0', size: 0, sizeHuman: '0 B' })).toBe(
      '需授权读取',
    )
  })

  it('adapts SMART health states: unavailable, NVMe-blocked, ok, warning, critical', () => {
    const unavail = adaptSmartHealth(null, 'Disk 0')
    expect(unavail.available).toBe(false)
    expect(unavail.healthSeverity).toBe('unavailable')
    expect(unavail.isNVMeBlocked).toBe(false)

    const nvmeBlocked = adaptSmartHealth(
      { available: false, healthy: false, source: 'nvme-ioctl-blocked' },
      'Apple NVMe',
    )
    expect(nvmeBlocked.available).toBe(false)
    expect(nvmeBlocked.isNVMeBlocked).toBe(true)

    const ok = adaptSmartHealth(
      {
        available: true,
        healthy: true,
        model: 'Samsung 990 PRO',
        temperature: 38,
        powerOnHours: 1200,
        reallocated: 0,
        pendingSectors: 0,
        uncorrectableErrors: 0,
      },
      'disk0',
    )
    expect(ok.available).toBe(true)
    expect(ok.healthSeverity).toBe('ok')
    expect(ok.healthLabel).toBe('良好')
    expect(ok.metrics.length).toBeGreaterThan(0)

    const warn = adaptSmartHealth(
      {
        available: true,
        healthy: true,
        temperature: 58,
        reallocated: 0,
        pendingSectors: 0,
        uncorrectableErrors: 0,
      },
      'disk1',
    )
    expect(warn.healthSeverity).toBe('warning')
    expect(warn.healthLabel).toBe('警告')

    const crit = adaptSmartHealth(
      {
        available: true,
        healthy: false,
        temperature: 68,
        reallocated: 12,
        pendingSectors: 4,
        uncorrectableErrors: 1,
      },
      'disk2',
    )
    expect(crit.healthSeverity).toBe('critical')
    expect(crit.healthLabel).toBe('危险')
  })
})

it('区分 SMART 属性缺失与实测为零', () => {
  const summary = { available: true, healthy: true, source: 'diskutil', reallocated: 0 }
  expect(adaptSmartHealth(summary, 'disk0').metrics[0].status).toBe('unavailable')
  expect(
    adaptSmartHealth({ ...summary, attributes: [{ id: 5, raw: 0 }] }, 'disk0').metrics[0].value,
  ).toBe('0')
})

it('与扫盘引擎的 ATA 及 NVMe 风险条件一致', () => {
  for (const risk of [
    { reallocated: 1 },
    { pendingSectors: 1 },
    { temperature: 60 },
    { criticalWarning: 1 },
    { percentageUsed: 100 },
    { mediaErrors: 1 },
    { availableSpare: 9, spareThreshold: 10 },
  ]) {
    expect(
      adaptSmartHealth({ available: true, healthy: true, ...risk }, 'disk').healthSeverity,
    ).toBe('critical')
  }
  const h = adaptSmartHealth(
    { available: true, healthy: true, percentageUsed: 90, mediaErrors: 0 },
    'disk',
  )
  expect(h.healthSeverity).toBe('warning')
  expect(h.metrics.find((m) => m.id === 'MEDIA')?.value).toBe('0')
})

describe('scan mode on external media', () => {
  const usb = { path: 'G:', driveType: 'logical', isRemovable: true, fileSystem: 'exFAT' }
  const external = {
    kind: 'disk',
    diskMode: 'scan',
    scanMode: 'full',
    preferRemovable: true,
  } as const

  it('starts recognized USB volumes with metadata and keeps explicit choices', () => {
    for (const fileSystem of ['exFAT', 'FAT32', 'FAT', 'NTFS']) {
      expect(chooseScanMode(external, { ...usb, fileSystem }, false)).toBe('quick')
    }
    expect(chooseScanMode(external, usb, false, 'deep')).toBe('deep')
    expect(chooseScanMode(external, usb, false, 'full')).toBe('full')
  })

  it('retains full coverage for unrecognized, physical and lost-partition scans', () => {
    expect(chooseScanMode(external, { ...usb, fileSystem: 'RAW' }, false)).toBe('full')
    expect(chooseScanMode(external, { ...usb, driveType: 'physical' }, false)).toBe('full')
    expect(chooseScanMode(external, usb, true)).toBe('full')
    expect(chooseScanMode({ ...external, preferRemovable: false }, usb, false)).toBe('full')
  })
})
