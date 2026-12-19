import { Button, Checkbox } from '../ui'
import { useState } from 'react'
import { Disc, RefreshCw } from 'lucide-react'
import type { Locale } from '../catalog'
import {
  adaptSmartHealth,
  formatDriveCapacity,
  formatDriveLabel,
  type BackendDrive,
  type BackendSmartHealth,
} from '../drive-adapters'
import type { WailsApp } from '../types/wails'

export interface Choice {
  source: string
  image?: boolean
  health?: BackendSmartHealth
  error?: string
}

export function useBatchSources(app: WailsApp) {
  const [choices, setChoices] = useState<Choice[]>([])
  function check(source: string) {
    const request: Choice = { source }
    setChoices((items) =>
      items.some((item) => item.source === source)
        ? items.map((item) => (item.source === source ? request : item))
        : items.length < 64
          ? [...items, request]
          : items,
    )
    // Match the individual request so a late reply cannot reselect a disk
    // or populate a different device that has taken the same drive letter.
    const finish = (reply: Partial<Choice>) =>
      setChoices((items) => items.map((item) => (item === request ? { ...item, ...reply } : item)))
    void app
      .QueryDiskHealth(source)
      .then((health) => finish({ health: health ?? { available: false, healthy: false } }))
      .catch((e) => finish({ error: String(e) }))
  }
  function addImages(paths: string[]) {
    setChoices((items) => {
      const unique = [...new Set(paths)].filter(
        (source) => !items.some((item) => item.source === source),
      )
      return [...items, ...unique.map((source) => ({ source, image: true }))].slice(0, 64)
    })
  }
  function remove(source: string) {
    setChoices((items) => items.filter((item) => item.source !== source))
  }
  return { choices, check, addImages, remove, clear: () => setChoices([]) }
}

export function batchIssue(
  item: Choice,
  all: Choice[],
  disks: BackendDrive[],
  requireSmart: boolean,
  en: boolean,
) {
  if (item.image) return ''
  if (!disks.some((d) => d.path === item.source))
    return en ? 'Disconnected. Remove this device.' : '设备已断开，请移除'
  if (item.error) return item.error
  const h = item.health
  if (!h) return en ? 'Checking device…' : '正在读取设备信息…'
  if (h.source === 'identity-conflict')
    return en ? 'Conflicting device identities' : '设备序列号冲突，请核对设备'
  if (adaptSmartHealth(h, item.source).healthSeverity === 'critical')
    return en ? 'SMART warning. Stop and back up first.' : 'SMART 提示高风险，请先抢救数据'
  if (h.deviceId && all.some((other) => other !== item && other.health?.deviceId === h.deviceId))
    return en
      ? 'Same physical disk. Select only one entry.'
      : '属于同一块盘，请只保留整盘或一个分区'
  if (!h.serial?.trim() && !h.deviceId) {
    if (h.source === 'volume-unresolved')
      return en
        ? 'Select the physical disk instead of this volume.'
        : '无法确认分区归属，请改选物理磁盘'
    if (h.source === 'metadata-only' || h.source === 'device-open-failed')
      return en
        ? 'Check the connection and retry as administrator.'
        : '请检查连接，以管理员身份打开后重新核对'
    return en
      ? 'No stable device ID. Try the physical disk or run a single read test.'
      : '无法取得序列号或稳定的硬件标识。请改选物理磁盘，或单盘只读检测。'
  }
  if (
    h.serial?.trim() &&
    all.some(
      (other) =>
        other !== item &&
        other.health?.serial?.trim().toUpperCase() === h.serial?.trim().toUpperCase(),
    )
  )
    return en
      ? 'Duplicate serial. Select the disk or one partition.'
      : '序列号重复，同一块盘只选一次'
  if (requireSmart && !h.available)
    return en ? 'SMART required but unavailable' : '未读到要求的 SMART 数据'
  return ''
}

type DeviceActionsProps = {
  en: boolean
  batch?: boolean
  full?: boolean
  refresh: () => void
  pickImage: () => void
}
export function DeviceActions({ en, batch, full, refresh, pickImage }: DeviceActionsProps) {
  return (
    <>
      <Button size="small" onClick={refresh} startIcon={<RefreshCw size={13} />}>
        {en ? 'Refresh drives' : '刷新设备'}
      </Button>
      <Button size="small" onClick={pickImage} disabled={full} startIcon={<Disc size={14} />}>
        {batch ? (en ? 'Add image' : '添加镜像') : en ? 'Select image' : '选择镜像'}
      </Button>
    </>
  )
}

type Props = {
  batch: ReturnType<typeof useBatchSources>
  disks: BackendDrive[]
  locale: Locale
  requireSmart: boolean
  refresh: () => void
  pickImage: () => void
}
export function SurfaceSources({ batch, disks, locale, requireSmart, refresh, pickImage }: Props) {
  const en = locale === 'en'
  const { choices, remove, check } = batch
  const entries = [
    ...disks,
    ...choices
      .filter((t) => !disks.some((d) => d.path === t.source))
      .map((t) => ({ path: t.source })),
  ]
  return (
    <>
      <p>
        {en
          ? 'Select 2–64 sources. Serial numbers or hardware IDs are checked automatically. Select a physical disk only once, even if it has several volumes.'
          : '勾选 2–64 个来源，自动核对序列号，读不到时使用稳定的硬件标识。同一块硬盘只选一次，不要同时勾选整盘和它的分区。'}
      </p>
      <div className="sf-actions">
        <strong>
          {en ? 'Selected' : '已选'} {choices.length} / 64
        </strong>
        <DeviceActions
          en={en}
          batch
          full={choices.length >= 64}
          refresh={refresh}
          pickImage={pickImage}
        />
      </div>
      <div className="sf-sources">
        {entries.map((d) => {
          const item = choices.find((t) => t.source === d.path)
          const issue = item && batchIssue(item, choices, disks, requireSmart, en)
          const exists = disks.some((disk) => disk.path === d.path)
          return (
            <div className="sf-actions" key={d.path}>
              <Checkbox
                className="sf-path"
                checked={!!item}
                disabled={!item && choices.length >= 64}
                onChange={() => (item ? remove(d.path) : check(d.path))}
              >
                {exists ? formatDriveLabel(d, locale) + ' · ' + formatDriveCapacity(d) : d.path}
              </Checkbox>
              {item?.health?.serial && <code>{item.health.serial}</code>}
              {item?.health?.deviceId && !item.health.serial && (
                <code title={item.health.deviceId}>
                  {en ? 'Hardware ID' : '硬件标识'} · {item.health.deviceId.slice(0, 8)}…
                </code>
              )}
              {item && !item.image && (
                <>
                  {issue ? (
                    <span
                      role="status"
                      className={item.health || item.error || !exists ? 'sf-issue' : ''}
                    >
                      {issue}
                    </span>
                  ) : (
                    <small>
                      {item.health?.available
                        ? 'SMART ✓'
                        : en
                          ? 'No SMART · read test only'
                          : '未读到 SMART，可只读检测'}
                    </small>
                  )}
                  {exists && (item.health || item.error) && (
                    <Button type="button" size="small" onClick={() => check(d.path)}>
                      {en ? 'Check again' : '重新核对'}
                    </Button>
                  )}
                </>
              )}
            </div>
          )
        })}
      </div>
    </>
  )
}
