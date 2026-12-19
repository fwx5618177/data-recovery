import type { Locale, ScanMode, ToolTarget } from './catalog'
import { formatSize } from './formatters'

export interface BackendDrive {
  path: string
  name?: string
  size?: number
  sizeHuman?: string
  driveType?: string // 'physical' | 'logical' | 'dev-placeholder'
  fileSystem?: string
  isRemovable?: boolean
}

// Only the external-media entry point recommends metadata mode. A user
// selecting Full or Deep must never silently lose the signature sweep.
export function chooseScanMode(
  target: Extract<ToolTarget, { kind: 'disk' }> | undefined,
  drive: BackendDrive | null,
  includeDeletedPartitions: boolean,
  choice?: ScanMode,
): ScanMode {
  if (choice) return choice
  if (
    target?.preferRemovable &&
    !includeDeletedPartitions &&
    drive?.driveType === 'logical' &&
    /^(exfat|fat(12|16|32)?|ntfs)$/i.test(drive.fileSystem?.trim() ?? '')
  )
    return 'quick'
  return target?.scanMode ?? 'full'
}

export interface BackendSmartHealth {
  deviceId?: string
  available: boolean
  healthy: boolean
  model?: string
  serial?: string
  powerOnHours?: number
  attributes?: { id: number; raw: number }[]
  reallocated?: number
  pendingSectors?: number
  uncorrectableErrors?: number
  temperature?: number
  notes?: string
  source?: string
  criticalWarning?: number
  percentageUsed?: number
  availableSpare?: number
  spareThreshold?: number
  mediaErrors?: number
}

export interface SmartMetricRow {
  id: string
  name: string
  value: string
  status: 'ok' | 'warning' | 'critical' | 'unavailable'
}

export interface SmartReportModel {
  available: boolean
  isNVMeBlocked: boolean
  healthLabel: '良好' | '警告' | '危险' | '不可用'
  healthSeverity: 'ok' | 'warning' | 'critical' | 'unavailable'
  model: string
  serial: string
  temperatureText: string
  powerOnText: string
  source: string
  notes: string
  metrics: SmartMetricRow[]
}

export interface PartitionedDrives {
  logical: BackendDrive[]
  physical: BackendDrive[]
  placeholders: BackendDrive[]
}

/**
 * 将后端 GetDrives() 返回的扁平列表拆分为逻辑分区、物理盘、开发占位卡。
 * 当系统只返回物理盘（如 macOS / Linux）或只返回逻辑盘时，供界面智能选择默认视图。
 */
export function partitionDrives(drives: BackendDrive[]): PartitionedDrives {
  const logical: BackendDrive[] = []
  const physical: BackendDrive[] = []
  const placeholders: BackendDrive[] = []

  for (const d of drives) {
    if (!d) continue
    if (d.driveType === 'dev-placeholder') {
      placeholders.push(d)
    } else if (d.driveType === 'physical') {
      physical.push(d)
    } else {
      logical.push(d)
    }
  }
  return { logical, physical, placeholders }
}

/**
 * 提取磁盘卡片的主徽标文字（如 Windows "C:/"、macOS "disk2"、Linux "sda1"）
 */
export function extractDriveShortCode(drive: BackendDrive): string {
  const path = String(drive.path || '').trim()
  const winLetter = path.match(/([A-Za-z]):[\\/]?$/)
  if (winLetter) return `${winLetter[1].toUpperCase()}:/`
  const physWin = path.match(/PhysicalDrive(\d+)/i)
  if (physWin) return `磁盘 ${physWin[1]}`
  const unixDev = path.match(/\/dev\/(r?disk\d+(?:s\d+)?|[a-z]+\d*(?:n\d+p?\d*)?)$/i)
  if (unixDev) return unixDev[1]
  return drive.name?.trim() || path || '未知磁盘'
}

// 仅用于选择器显示。选项值和扫描请求始终保留后端返回的原始路径。
export function formatDriveLabel(drive: BackendDrive, locale: Locale): string {
  const { path } = drive
  const name = drive.name?.trim() || ''
  const label = name === path ? '' : name
  const letter = path.match(/^(?:\\\\[.?]\\)?([a-z]:)[\\/]?$/i)?.[1].toUpperCase()
  if (letter) {
    if (!label || label.toUpperCase() === letter) return letter
    if (locale === 'en' && label === `本地磁盘 (${letter})`) return `Local Disk (${letter})`
    return label.toUpperCase().endsWith(`(${letter})`) ? label : `${label} (${letter})`
  }

  const number = path.match(/^\\\\[.?]\\PhysicalDrive(\d+)$/i)?.[1]
  if (number) {
    const prefix = `物理磁盘 ${number}`
    const disk = locale === 'en' ? `Physical Disk ${number}` : prefix
    // Windows 在编号后附加型号和总线，保留这些信息以区分同容量设备。
    if (label === prefix || label.startsWith(prefix + ' ')) return disk + label.slice(prefix.length)
    return label ? `${disk} · ${label}` : disk
  }

  return [path, label].filter(Boolean).join(' · ')
}

/**
 * 格式化磁盘容量文本：优先使用后端 sizeHuman，否则用 formatSize 计算。
 */
export function formatDriveCapacity(drive: BackendDrive): string {
  const human = drive.sizeHuman?.trim()
  if (human && human !== '0 B' && human !== '0B') return human
  if (typeof drive.size === 'number' && drive.size > 0) return formatSize(drive.size)
  return '需授权读取'
}

/**
 * 将后端 QueryDiskHealth 返回的 SmartHealth 转换为 SmartModal 展示模型。
 */
export function adaptSmartHealth(
  raw: BackendSmartHealth | null | undefined,
  fallbackName: string,
): SmartReportModel {
  if (!raw || !raw.available) {
    const source = raw?.source || 'unavailable'
    const isNVMeBlocked = source.includes('nvme') && source.includes('blocked')
    return {
      available: false,
      isNVMeBlocked,
      healthLabel: '不可用',
      healthSeverity: 'unavailable',
      model: raw?.model || fallbackName,
      serial: raw?.serial || '--',
      temperatureText: '--',
      powerOnText: '--',
      source,
      notes: raw?.notes || '当前设备未返回 S.M.A.R.T. 健康数据。',
      metrics: [],
    }
  }

  const reallocated = Number(raw.reallocated || 0)
  const pending = Number(raw.pendingSectors || 0)
  const uncorrectable = Number(raw.uncorrectableErrors || 0)
  const temp = Number(raw.temperature || 0)
  const hours = Number(raw.powerOnHours || 0)

  const lowSpare =
    raw.availableSpare != null &&
    raw.spareThreshold != null &&
    raw.availableSpare < raw.spareThreshold
  const hasCritical =
    !raw.healthy ||
    uncorrectable > 0 ||
    reallocated > 0 ||
    pending > 0 ||
    temp >= 60 ||
    (raw.criticalWarning ?? 0) !== 0 ||
    (raw.percentageUsed ?? 0) >= 100 ||
    (raw.mediaErrors ?? 0) > 0 ||
    lowSpare
  const hasWarning = !hasCritical && (temp >= 55 || (raw.percentageUsed ?? 0) >= 90)

  const healthSeverity: SmartReportModel['healthSeverity'] = hasCritical
    ? 'critical'
    : hasWarning
      ? 'warning'
      : 'ok'
  const healthLabel: SmartReportModel['healthLabel'] = hasCritical
    ? '危险'
    : hasWarning
      ? '警告'
      : '良好'

  const metrics: SmartMetricRow[] = [
    {
      id: '0x05',
      name: '重映射扇区计数 (Reallocated Sectors)',
      value: String(reallocated),
      status: reallocated > 0 ? 'critical' : 'ok',
    },
    {
      id: '0xC5',
      name: '待映射摇摆扇区 (Current Pending Sectors)',
      value: String(pending),
      status: pending > 0 ? 'critical' : 'ok',
    },
    {
      id: '0xC6',
      name: '不可纠正错误 (Uncorrectable Errors)',
      value: String(uncorrectable),
      status: uncorrectable > 0 ? 'critical' : 'ok',
    },
    {
      id: '0xC2',
      name: '设备温度 (Temperature)',
      value: temp > 0 ? `${temp} °C` : '--',
      status: temp >= 60 ? 'critical' : temp >= 55 ? 'warning' : 'ok',
    },
    {
      id: '0x09',
      name: '累计通电时间 (Power-On Hours)',
      value:
        hours > 0
          ? `${hours.toLocaleString()} 小时 (约 ${(hours / 24 / 365).toFixed(1)} 年)`
          : '--',
      status: 'ok',
    },
  ]

  // A driver may expose only its overall status. A missing ATA counter
  // must remain distinguishable from an observed raw value of zero.
  for (const row of metrics) {
    const id = Number(row.id)
    const measured =
      raw.attributes?.some((attr) => attr.id === id) || (id === 198 && raw.source === 'native-nvme')
    if (!measured && (row.value === '0' || row.value === '--')) {
      row.value = '未获取'
      row.status = 'unavailable'
    }
  }

  const nvme = (
    id: string,
    name: string,
    n: number | undefined,
    status: SmartMetricRow['status'],
    unit = '',
  ) => {
    if (n != null) metrics.push({ id, name, value: n + unit, status })
  }
  nvme('WARN', 'NVMe 关键警告', raw.criticalWarning, raw.criticalWarning ? 'critical' : 'ok')
  nvme('MEDIA', 'NVMe 介质错误', raw.mediaErrors, raw.mediaErrors ? 'critical' : 'ok')
  nvme(
    'USED',
    'NVMe 已用寿命指标',
    raw.percentageUsed,
    (raw.percentageUsed ?? 0) >= 100
      ? 'critical'
      : (raw.percentageUsed ?? 0) >= 90
        ? 'warning'
        : 'ok',
    '%',
  )
  nvme('SPARE', 'NVMe 可用备用空间', raw.availableSpare, lowSpare ? 'critical' : 'ok', '%')
  nvme('LIMIT', 'NVMe 备用空间阈值', raw.spareThreshold, 'ok', '%')
  return {
    available: true,
    isNVMeBlocked: false,
    healthLabel,
    healthSeverity,
    model: raw.model || fallbackName,
    serial: raw.serial || '--',
    temperatureText: temp > 0 ? `${temp}°C` : '--',
    powerOnText: hours > 0 ? `${hours.toLocaleString()} 小时` : '--',
    source: raw.source || 'native',
    notes: raw.notes || '',
    metrics,
  }
}
