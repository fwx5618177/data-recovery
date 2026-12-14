import React, { useState, useEffect } from 'react'
import {
  Activity,
  Archive,
  ChevronRight,
  Disc,
  FileInput,
  FileSearch,
  FolderOpen,
  Pause,
  Square,
  Plus,
  Play,
  RefreshCw,
  ShieldCheck,
  SlidersHorizontal,
} from 'lucide-react'
import type { Locale } from '../catalog'
import {
  adaptSmartHealth,
  formatDriveCapacity,
  formatDriveLabel,
  type BackendDrive,
  type BackendSmartHealth,
} from '../drive-adapters'
import type { useSurfaceTask } from '../hooks/useSurfaceTask'
import {
  confirmedTargets,
  newSurfaceRequest,
  surfaceModes,
  type GradePolicy,
  type SurfaceBatchPlan,
  type SurfaceRequest,
  type SurfaceResult,
  type SurfaceTarget,
  type SurfaceTask,
} from '../surface'
import type { WailsApp } from '../types/wails'
import { SurfaceCapture } from './SurfaceCapture'
import { SurfaceBatch } from './SurfaceBatch'
import { SurfaceBatchReview } from './SurfaceBatchReview'
import { SurfaceDashboard } from './SurfaceDashboard'
import './surface.css'

type Props = {
  app: WailsApp
  locale: Locale
  drives: BackendDrive[]
  refresh: () => Promise<void>
  surface: ReturnType<typeof useSurfaceTask>
  busy: boolean
}

const copy = {
  quick: ['快速', 'Quick', '读取开头 1 GiB', 'Read the first GiB'],
  full: ['完整', 'Full', '按顺序读取全部范围', 'Read all blocks in order'],
  deep: ['深度复测', 'Deep', '全范围读取并复测异常区域', 'Read all and retest anomalies'],
  random: ['随机', 'Random', '按伪随机顺序读取全部块', 'Read all blocks in shuffled order'],
}

const rules: [keyof GradePolicy, string, string, number][] = [
  ['reviewSlow', '慢块复检数', 'Review slow blocks', 1000000],
  ['rejectSlow', '慢块拒收数', 'Reject slow blocks', 1000000],
  ['failErrors', 'F 级读错数', 'Grade F errors', 10000],
  ['reviewWear', '磨损复检 (%)', 'Review wear (%)', 100],
  ['reviewTemp', '温度复检 (°C)', 'Review °C', 60],
]

function importStatus(task: SurfaceTask, en: boolean) {
  if (task.captureDirectory && task.state === 'running')
    return en
      ? 'Capturing the selected window, importing and verifying…'
      : '正在连续截图、导入并核验…'
  const count = task.imported ?? 0
  const progress = `${count} / ${task.importTotal}`
  switch (task.state) {
    case 'running':
      return en ? `Importing ${task.importTotal} records…` : `正在导入 ${task.importTotal} 份记录…`
    case 'stopping':
      return en ? 'Stopping import…' : '正在停止导入…'
    case 'cancelled':
      return en ? `Import stopped · ${progress}` : `导入已停止 · ${progress}`
    case 'failed':
      if (count === task.importTotal)
        return en ? `Export incomplete · ${progress} imported` : `导出未完成 · 已导入 ${progress}`
      if (!count) return en ? `Import failed · ${progress}` : `导入失败 · ${progress}`
      return en ? `Partially imported · ${progress}` : `部分导入失败 · 已导入 ${progress}`
    default:
      return en ? `Imported · ${progress}` : `导入完成 · ${progress}`
  }
}

export function SurfacePage({ app, locale, drives, refresh, surface, busy }: Props) {
  const en = locale === 'en'
  const { task, active } = surface
  const [req, setReq] = useState<SurfaceRequest>(() => task?.request ?? newSurfaceRequest())
  const [batch, setBatch] = useState(false)
  const [targets, setTargets] = useState<SurfaceTarget[]>([])
  const [jobs, setJobs] = useState(1)
  const [review, setReview] = useState<SurfaceBatchPlan | null>(null)
  const [confirmed, setConfirmed] = useState<boolean[]>([])
  const [image, setImage] = useState('')
  const [configuring, setConfiguring] = useState(false)
  const [archive, setArchive] = useState<SurfaceResult | null>(null)
  const [reportPath, setReportPath] = useState('')
  const [health, setHealth] = useState<BackendSmartHealth | null>(null)
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [verified, setVerified] = useState('')
  const [auditPin, setAuditPin] = useState('')
  const [audit, setAudit] = useState<Awaited<ReturnType<WailsApp['AuditSurfaceBatch']>> | null>(
    null,
  )
  const [auditing, setAuditing] = useState(false)

  const update = (patch: Partial<SurfaceRequest>) => setReq((current) => ({ ...current, ...patch }))
  const run = async (action: () => Promise<void>) => {
    if (pending) return
    setError('')
    setPending(true)
    try {
      await action()
    } catch (e) {
      setError(String(e))
    } finally {
      setPending(false)
    }
  }

  const checkBatch = (current: boolean) =>
    run(async () => {
      const folder = current
        ? ''
        : await app.SelectDirectory(
            en ? 'Select a native batch folder' : '选择包含 index.json 的原生扫盘批次目录',
          )
      if (!current && !folder) return
      setAudit(null)
      setAuditing(true)
      try {
        setAudit(await app.AuditSurfaceBatch(folder, auditPin.trim()))
      } finally {
        setAuditing(false)
      }
    })
  const pickReport = () =>
    run(async () => {
      const file = await app.SelectFile(
        en ? 'Review a saved report' : '查看已保存的读测报告',
        'result.json',
        '*.json',
      )
      if (file) {
        setArchive(await app.LoadSurfaceReport(file))
        setReportPath(file)
        setConfiguring(false)
      }
    })
  const exportReport = (pdf: boolean) =>
    run(async () => {
      const output = await app.SelectDirectory(
        en ? 'Choose a report folder' : '选择离线报告的保存目录',
      )
      if (output) await app.OpenFolder(await app.ExportSurfaceReport(reportPath, output, pdf))
    })
  const importReports = () =>
    run(async () => {
      const output =
        req.output ||
        (await app.SelectDirectory(
          en ? 'Choose a folder for imported reports' : '选择导入报告的保存目录',
        ))
      if (!output) return
      if (await surface.start({ importFiles: true, output, pdf: req.pdf })) {
        update({ output })
        setArchive(null)
        setConfiguring(false)
      }
    })
  const pickBatch = (directory?: string) =>
    run(async () => {
      const dir =
        directory ||
        (await app.SelectDirectory(
          en ? 'Select the original batch folder' : '选择原批次目录（含 plan.json）',
        ))
      if (!dir) return
      const preview = await app.LoadSurfaceBatchPlan(dir)
      setReview(preview)
      setConfirmed([])
      setHealth(null)
      setImage('')
      setTargets([])
      setBatch(true)
      setJobs(preview.request.jobs || 1)
      setReq(preview.request)
      setArchive(null)
      setConfiguring(true)
    })
  const pickCheckpoint = () =>
    run(async () => {
      const file = await app.SelectFile(
        en ? 'Resume a scan' : '选择原任务的断点',
        'progress.json',
        '*.json',
      )
      if (!file) return
      const options = await app.LoadSurfaceCheckpoint(file)
      setReview(null)
      setConfirmed([])
      setHealth(null)
      setImage('')
      setBatch(false)
      setTargets([])
      setReq({ ...options, pdf: req.pdf })
      setArchive(null)
      setConfiguring(true)
    })
  const select = (path: string, isImage: boolean) => {
    setImage(isImage ? path : '')
    setHealth(null)
    update(
      req.resumeFrom
        ? { source: path }
        : { source: path, serial: '', requireSmart: batch && req.requireSmart },
    )
  }
  const pickImage = () =>
    run(async () => {
      const file = await app.SelectImageFile()
      if (file) select(file, true)
    })
  const chooseOutput = () =>
    run(async () => {
      const path = await app.SelectDirectory(
        en ? 'Choose a report folder on another disk' : '选择其他盘上的报告保存目录',
      )
      if (path) update({ output: path })
    })
  const previewSmart = () =>
    run(async () => {
      const snapshot = await app.QueryDiskHealth(req.source)
      setHealth(snapshot)
      if (!req.resumeFrom && !req.serial && snapshot.serial) update({ serial: snapshot.serial })
    })
  const start = (request: SurfaceRequest) =>
    run(async () => {
      for (const item of request.targets ?? [request]) {
        if (drives.some((d) => d.path === item.source) && (await app.IsSystemDrive(item.source))) {
          if (
            !globalThis.confirm(
              item.source +
                (en
                  ? ' is a system drive. Reading it can slow the system. Continue?'
                  : ' 是系统盘，读测可能导致系统变慢。确认继续吗？'),
            )
          )
            return
        }
      }
      if (await surface.start(request)) {
        setArchive(null)
        setConfiguring(false)
      }
    })
  const reset = () => {
    setReview(null)
    setConfirmed([])
    setHealth(null)
    setArchive(null)
    setError('')
    setImage('')
    setBatch(false)
    setTargets([])
    setReq({ ...newSurfaceRequest(), output: req.output, pdf: req.pdf })
    setConfiguring(true)
  }
  const disks = drives.filter((d) => d.driveType !== 'dev-placeholder')
  const disk = disks.find((d) => d.path === req.source)
  const form = !active && (configuring || (!archive && !task))
  const result = archive ?? task?.result
  useEffect(() => {
    if (!form || pending || review) return
    return window.runtime?.EventsOn('files:dropped', (paths) => {
      if (!Array.isArray(paths) || typeof paths[0] !== 'string') return
      if (/\.(img|raw|dd|iso|bin|001)$/i.test(paths[0])) select(paths[0], true)
      else setError(en ? 'Select a raw image file' : '拖入时请选择原始盘镜像')
    })
  }, [form, pending, req.resumeFrom, batch, req.requireSmart, review])

  const smart = health && adaptSmartHealth(health, req.source)
  const serialMismatch = !!(
    health &&
    req.serial.trim() &&
    health.serial?.trim() !== req.serial.trim()
  )
  const missingRequiredSmart = !!(health && req.requireSmart && !health.available)
  const unsafe =
    serialMismatch ||
    missingRequiredSmart ||
    smart?.healthSeverity === 'critical' ||
    health?.source === 'identity-conflict'
  const canAdd =
    !!(disk || image) &&
    !unsafe &&
    (!disk || !!req.serial.trim()) &&
    targets.length < 64 &&
    !targets.some((t) => t.source === req.source || (t.serial && t.serial === req.serial.trim()))
  const addSource = () => {
    if (!canAdd) return
    setTargets([...targets, { source: req.source, serial: req.serial.trim() }])
    select('', false)
  }
  const selected = review ? confirmedTargets(review.sources, confirmed) : targets
  const canStart =
    !pending &&
    !busy &&
    !unsafe &&
    !!req.output &&
    (batch ? !!selected && selected.length >= (review ? 1 : 2) && !req.source : !!(disk || image))
  const resuming = !!req.resumeFrom || !!review
  const localeIndex = en ? 1 : 0
  const configure = (
    <button className="btn btn--sm" onClick={reset} disabled={pending}>
      <RefreshCw size={13} />
      {en ? 'New test' : '新建检测'}
    </button>
  )
  return (
    <section className="surface-pane">
      <header>
        <h1>
          <Activity size={17} />
          {en ? 'Surface Scan & Grading' : '扫盘与定级'}
        </h1>
        <div className="sf-actions">
          {!active && (
            <>
              <button className="btn btn--sm" onClick={pickReport} disabled={pending}>
                <FileSearch size={13} />
                {en ? 'Open result' : '查看历史报告'}
              </button>
              <button className="btn btn--sm" onClick={importReports} disabled={pending || busy}>
                <FileInput size={13} />
                {en ? 'Import HD Tune / Victoria' : '导入 HD Tune / Victoria'}
              </button>
              <button className="btn btn--sm" onClick={pickCheckpoint} disabled={pending}>
                <Archive size={13} />
                {en ? 'Load checkpoint' : '载入断点'}
              </button>
              <button className="btn btn--sm" onClick={() => pickBatch()} disabled={pending}>
                <FolderOpen size={13} />
                {en ? 'Load batch' : '载入原批次'}
              </button>
              {(!form || resuming) && configure}
            </>
          )}
          {task?.state === 'running' && (
            <>
              {!task.importTotal && (
                <button
                  className="btn btn--sm"
                  disabled={pending}
                  onClick={() => run(() => app.PauseSurfaceTask(task.id, !task.paused))}
                >
                  {task.paused ? <Play size={13} /> : <Pause size={13} />}
                  {task.paused ? (en ? 'Continue' : '继续读测') : en ? 'Pause' : '暂停'}
                </button>
              )}
              <button className="btn btn--danger btn--sm" onClick={surface.stop}>
                <Square size={13} />
                {task.importTotal
                  ? en
                    ? 'Stop import'
                    : '停止导入'
                  : en
                    ? 'Stop & save'
                    : '停止并保存断点'}
              </button>
            </>
          )}
          {task?.state === 'stopping' && <span role="status">{en ? 'Saving…' : '正在保存…'}</span>}
        </div>
      </header>
      <div className="sf-body">
        {(error || surface.error) && (
          <div role="alert" className="sf-alert">
            {error || surface.error}
          </div>
        )}
        {!active && (
          <SurfaceCapture
            app={app}
            en={en}
            disabled={pending || busy}
            run={run}
            start={async (captureApproval) => {
              if (await surface.start({ captureApproval })) {
                setArchive(null)
                setConfiguring(false)
              }
            }}
          />
        )}
        {!active && (
          <details className="sf-card">
            <summary>
              {en ? 'Verify native reports and block logs' : '核验原生扫盘报告和逐块日志'}
            </summary>
            <p>
              {en
                ? 'Enter a previously saved digest to check for changes. Leave blank for a first consistency check.'
                : '首次核验可留空，核对内部一致性后请另存摘要。复核时填入先前独立保存的摘要。'}
            </p>
            <div className="sf-actions">
              <input
                type="text"
                placeholder={en ? 'Optional SHA-256' : '可选的 SHA-256 摘要'}
                maxLength={64}
                disabled={pending}
                value={auditPin}
                onChange={(e) => {
                  setAuditPin(e.target.value)
                  setAudit(null)
                }}
              />
              {task && !task.importTotal && (
                <button className="btn btn--sm" disabled={pending} onClick={() => checkBatch(true)}>
                  {en ? 'Verify current batch' : '核验本次检测'}
                </button>
              )}
              <button className="btn btn--sm" disabled={pending} onClick={() => checkBatch(false)}>
                {en ? 'Select batch' : '选择历史批次核验'}
              </button>
              {auditing && (
                <button
                  className="btn btn--sm"
                  onClick={() => void app.StopSurfaceAudit().catch((e) => setError(String(e)))}
                >
                  {en ? 'Cancel verification' : '取消核验'}
                </button>
              )}
            </div>
            {audit && (
              <div className="sf-path" role="status">
                <p>
                  {audit.pinned
                    ? en
                      ? 'Matches saved digest'
                      : '与留存摘要一致'
                    : en
                      ? 'Consistency check passed'
                      : '内部一致性核验通过'}{' '}
                  · {audit.fileCount} {en ? 'files' : '份文件'} · {audit.directory}
                </p>
                <p>SHA-256 · {audit.digest}</p>
                {audit.warnings?.map((w) => (
                  <p key={w}>{w}</p>
                ))}
              </div>
            )}
          </details>
        )}
        {form ? (
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (!canStart) return
              if (!batch) start(req)
              else if (selected) start({ ...req, targets: selected, jobs })
            }}
          >
            {resuming && (
              <div className="sf-card sf-path">
                <strong>
                  {review ? (en ? 'Previous batch' : '续扫批次') : en ? 'Checkpoint' : '续扫断点'}
                </strong>{' '}
                {req.resumeBatch || req.resumeFrom}
                <p>
                  {review
                    ? en
                      ? 'Confirm all sources and choose a folder outside the old batch. Previous records will be preserved.'
                      : '请逐项核对，并选择原批次之外的保存位置。续扫将自动新建子目录，保留原批次。'
                    : en
                      ? 'Select the original source and a report folder. Options are locked.'
                      : '请重新选择原检测源和报告目录，检测参数沿用断点配置。'}
                  {!!req.limitBytes && (
                    <span>
                      {' '}
                      · {en ? 'Read limit' : '读取上限'} {req.limitBytes} B
                    </span>
                  )}
                </p>
              </div>
            )}
            <fieldset className="sf-card" disabled={pending}>
              <div className="sf-actions">
                <h2>
                  {review
                    ? en
                      ? 'Confirm batch sources'
                      : '核对批次来源'
                    : en
                      ? 'Select a disk or image'
                      : '选择检测源'}
                </h2>
                {!resuming && (
                  <label>
                    <input
                      type="checkbox"
                      checked={batch}
                      onChange={(e) => {
                        setBatch(e.target.checked)
                        setTargets([])
                      }}
                    />
                    {en ? 'Batch test' : '批量检测'}
                  </label>
                )}
                {batch && (
                  <label>
                    {en ? 'Concurrent tests' : '同时检测'}{' '}
                    <select
                      aria-label={en ? 'Concurrency' : '并发数'}
                      value={jobs}
                      onChange={(e) => setJobs(Number(e.target.value))}
                    >
                      {Array.from({ length: 8 }, (_, i) => (
                        <option value={i + 1} key={i}>
                          {i + 1}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
                {batch && (
                  <label>
                    <input
                      type="checkbox"
                      checked={req.requireSmart}
                      disabled={resuming}
                      onChange={(e) => update({ requireSmart: e.target.checked })}
                    />
                    {en ? 'Require SMART on devices' : '实体盘缺少 SMART 时停止'}
                  </label>
                )}
              </div>
              {review ? (
                <SurfaceBatchReview
                  locale={locale}
                  sources={review.sources}
                  confirmed={confirmed}
                  onConfirm={setConfirmed}
                />
              ) : (
                <>
                  <div className="sf-actions">
                    <select
                      aria-label={en ? 'Device' : '设备'}
                      value={disk?.path ?? ''}
                      onChange={(e) => select(e.target.value, false)}
                    >
                      <option value="">
                        {image
                          ? en
                            ? 'Image selected'
                            : '已选择镜像'
                          : en
                            ? 'Select a disk or partition'
                            : '选择硬盘或分区'}
                      </option>
                      {disks.map((d) => (
                        <option key={d.path} value={d.path}>
                          {formatDriveLabel(d, locale)} · {formatDriveCapacity(d)}
                        </option>
                      ))}
                    </select>
                    <button
                      type="button"
                      className="btn btn--sm"
                      aria-label={en ? 'Refresh drives' : '刷新设备'}
                      onClick={() => run(refresh)}
                    >
                      <RefreshCw size={14} />
                    </button>
                    <button type="button" className="btn btn--sm" onClick={pickImage}>
                      <Disc size={14} />
                      {en ? 'Select image' : '选择镜像'}
                    </button>
                  </div>
                  {image && <p className="sf-path">{image}</p>}
                  {disk && (
                    <>
                      <div className="sf-actions">
                        <button type="button" className="btn btn--sm" onClick={previewSmart}>
                          <ShieldCheck size={14} />
                          {en ? 'Check SMART' : '预查 SMART'}
                        </button>
                        <input
                          type="text"
                          placeholder={
                            batch
                              ? en
                                ? 'Expected serial (required)'
                                : '预期序列号（必填，预查时自动填入）'
                              : en
                                ? 'Expected serial (optional)'
                                : '预期序列号（可选，预查时自动填入）'
                          }
                          aria-label={en ? 'Expected serial' : '预期序列号'}
                          value={req.serial}
                          disabled={resuming}
                          onChange={(e) => update({ serial: e.target.value })}
                        />
                        {!batch && (
                          <label>
                            <input
                              type="checkbox"
                              checked={req.requireSmart}
                              disabled={resuming}
                              onChange={(e) => update({ requireSmart: e.target.checked })}
                            />
                            {en ? 'Require SMART' : '缺少 SMART 时停止'}
                          </label>
                        )}
                      </div>
                      {smart && (
                        <p className={unsafe ? 'sf-alert' : ''}>
                          {smart.model} · {smart.serial} · {smart.temperatureText} ·{' '}
                          {smart.healthLabel} {smart.notes}
                          {serialMismatch && (
                            <strong role="alert">
                              {en
                                ? ' Cannot verify the expected serial. Check the selected source.'
                                : ' 未能核对预期序列号，请确认检测源。'}
                            </strong>
                          )}
                          {missingRequiredSmart && (
                            <strong role="alert">
                              {en
                                ? ' Required SMART data is missing.'
                                : ' 未获取检测要求的 SMART 数据。'}
                            </strong>
                          )}
                        </p>
                      )}
                    </>
                  )}
                  {batch && (
                    <>
                      <div className="sf-actions">
                        <button
                          type="button"
                          className="btn btn--sm"
                          disabled={!canAdd}
                          onClick={addSource}
                        >
                          <Plus size={13} />
                          {en ? 'Add to batch' : '加入批次'}
                        </button>
                        {!!req.source && (
                          <button
                            type="button"
                            className="btn btn--sm"
                            onClick={() => select('', false)}
                          >
                            {en ? 'Clear selection' : '清空当前选择'}
                          </button>
                        )}
                        <span>
                          {en ? 'Queued' : '已加入'} {targets.length} / 64
                        </span>
                      </div>
                      <p>
                        {en
                          ? 'Add at least two sources. Check SMART or enter each device serial. Add or clear the current selection before starting.'
                          : '请逐个加入至少两个来源。实体盘须预查 SMART 或填写序列号。开始前需将当前选择加入批次或清空。'}
                      </p>
                      {!!targets.length && (
                        <div className="sf-scroll">
                          <table>
                            <tbody>
                              {targets.map((t, i) => (
                                <tr key={t.source}>
                                  <td>{i + 1}</td>
                                  <td>{t.source}</td>
                                  <td>{t.serial || (en ? 'Image' : '镜像')}</td>
                                  <td>
                                    <button
                                      type="button"
                                      className="sf-link"
                                      onClick={() => setTargets(targets.filter((_, j) => j !== i))}
                                    >
                                      {en ? 'Remove' : '移除'}
                                    </button>
                                  </td>
                                </tr>
                              ))}
                            </tbody>
                          </table>
                        </div>
                      )}
                    </>
                  )}
                  <p>
                    {image
                      ? en
                        ? 'Image speed does not represent the original disk. Hardware grade stays UNKNOWN.'
                        : '镜像速度只反映文件读取表现，硬盘等级为 UNKNOWN。'
                      : en
                        ? 'Use only on the intended device. Do not stress a failing disk or one awaiting recovery.'
                        : '确认目标设备。若硬盘异响、反复掉线或数据待抢救，请勿进行压力读测。'}
                  </p>
                </>
              )}
            </fieldset>
            <fieldset className="sf-card" disabled={resuming || pending}>
              <h2>{en ? 'Read-only test' : '只读检测模式'}</h2>
              <div className="sf-modes">
                {surfaceModes.map((mode) => (
                  <label key={mode} className={req.mode === mode ? 'sf-selected' : ''}>
                    <span>
                      <input
                        type="radio"
                        name="mode"
                        value={mode}
                        checked={req.mode === mode}
                        onChange={() => update({ mode })}
                      />
                      {copy[mode][localeIndex]}
                    </span>
                    <small>{copy[mode][localeIndex + 2]}</small>
                  </label>
                ))}
              </div>
              <details>
                <summary>
                  <SlidersHorizontal size={13} />
                  {en ? 'Passes, limits & grading criteria' : '轮次、保护设置与定级阈值'} ·{' '}
                  {req.passes || 1}
                  {en ? ' pass(es)' : ' 轮'} · {req.blockKiB} KiB
                </summary>
                <div className="sf-fields">
                  <label>
                    {en ? 'Passes' : '检测轮数'}
                    <input
                      type="number"
                      required
                      min={1}
                      max={5}
                      value={req.passes}
                      onChange={(e) => update({ passes: Number(e.target.value) })}
                    />
                  </label>
                  <label>
                    {en ? 'Block (KiB)' : '读块 (KiB)'}
                    <input
                      type="number"
                      required
                      min={4}
                      step={4}
                      max={16384}
                      value={req.blockKiB}
                      onChange={(e) => update({ blockKiB: Number(e.target.value) })}
                    />
                  </label>
                  <label>
                    {en ? 'Timeout (s)' : '单块超时 (秒)'}
                    <input
                      type="number"
                      required
                      min={1}
                      max={600}
                      value={req.timeoutSec}
                      onChange={(e) => update({ timeoutSec: Number(e.target.value) })}
                    />
                  </label>
                  <label>
                    {en ? 'Error limit' : '读错停止数'}
                    <input
                      type="number"
                      required
                      min={1}
                      max={10000}
                      value={req.maxErrors}
                      onChange={(e) => update({ maxErrors: Number(e.target.value) })}
                    />
                  </label>
                  <label>
                    {en ? 'SMART (s)' : 'SMART 间隔 (秒)'}
                    <input
                      type="number"
                      required
                      min={1}
                      max={3600}
                      value={req.smartIntervalSec}
                      onChange={(e) => update({ smartIntervalSec: Number(e.target.value) })}
                    />
                  </label>
                  {rules.map(([key, zh, english, max]) => (
                    <label key={key}>
                      {en ? english : zh}
                      <input
                        type="number"
                        required
                        value={req.policy[key]}
                        min={key === 'rejectSlow' ? req.policy.reviewSlow : 1}
                        max={max}
                        onChange={(e) =>
                          update({ policy: { ...req.policy, [key]: Number(e.target.value) } })
                        }
                      />
                    </label>
                  ))}
                </div>
                <p>
                  {en
                    ? 'A slow block takes at least 1 second. Grading thresholds do not override the 60 °C stop limit.'
                    : '慢块按单块耗时 ≥1 秒计算。温度达到 60 °C 时停止读测。定级阈值只影响本次检测。'}
                </p>
              </details>
            </fieldset>
            <fieldset className="sf-card" disabled={pending}>
              <h2>{en ? 'Report location' : '报告与逐块记录'}</h2>
              <div className="sf-actions">
                <button type="button" className="btn btn--sm" onClick={chooseOutput}>
                  <FolderOpen size={14} />
                  {en ? 'Choose folder' : '选择目录'}
                </button>
                <span className="sf-path">
                  {req.output ||
                    (en ? 'Choose a folder on a different disk' : '选择与被测实体盘分离的保存位置')}
                </span>
                <label>
                  <input
                    type="checkbox"
                    checked={req.pdf}
                    onChange={(e) => update({ pdf: e.target.checked })}
                  />
                  {en ? 'Include PDF' : '同时生成 PDF'}
                </label>
              </div>
              <p>
                {en
                  ? 'Each test creates a new folder for JSON, logs and HTML. PDF requires Chrome, Chromium or Edge.'
                  : '每次检测自动新建子目录保存 JSON、日志和 HTML。导出 PDF 需 Chrome、Chromium 或 Edge。'}
              </p>
              <p>
                {en
                  ? 'HD Tune / Victoria imports use this folder and PDF setting. Select up to 256 PNG, JPEG, TXT, LOG, CSV or JSON files for offline review.'
                  : '导入 HD Tune / Victoria 时沿用此目录和 PDF 设置。可多选最多 256 份 PNG、JPEG、TXT、LOG、CSV 或 JSON 记录离线核对。'}
              </p>
            </fieldset>
            <div className="sf-actions sf-submit">
              <span>
                {busy && (en ? 'Wait for the file task to finish' : '请等待文件扫描或恢复任务结束')}
              </span>
              <button className="btn btn--primary" disabled={!canStart} type="submit">
                <Play size={14} />
                {review
                  ? en
                    ? 'Resume batch'
                    : '继续整批检测'
                  : batch
                    ? en
                      ? 'Start batch'
                      : '开始批量扫盘'
                    : resuming
                      ? en
                        ? 'Resume'
                        : '继续扫盘'
                      : en
                        ? 'Start read test'
                        : '开始只读扫盘'}
              </button>
            </div>
          </form>
        ) : (
          <>
            {task && !archive && (
              <div className="sf-card">
                <div className="sf-actions">
                  <strong className="sf-path">
                    {task.importTotal
                      ? 'HD Tune / Victoria'
                      : task.entries
                        ? en
                          ? 'Batch summary'
                          : '批次汇总'
                        : task.request.source}
                  </strong>
                  {task.paused && <span role="status">{en ? 'Paused' : '已暂停'}</span>}
                  {(task.entries || task.batchDirectory) && task.state === 'cancelled' && (
                    <button
                      className="btn btn--sm btn--primary"
                      disabled={busy || pending}
                      onClick={() => pickBatch(task.batchDirectory || task.directory)}
                    >
                      <Play size={13} /> {en ? 'Review and resume batch' : '核对并续扫整批'}
                    </button>
                  )}
                  {task.checkpoint && (
                    <button
                      className="btn btn--sm btn--primary"
                      disabled={busy || pending}
                      onClick={() => start({ ...task.request, resumeFrom: task.checkpoint! })}
                    >
                      <Play size={13} /> {en ? 'Resume' : '从断点继续'}
                    </button>
                  )}
                  {task.report && (
                    <button
                      className="btn btn--sm"
                      onClick={() =>
                        run(() =>
                          task.importTotal
                            ? app.OpenSurfaceReport(task.id, false)
                            : app.ShowInFolder(task.report!),
                        )
                      }
                    >
                      {task.importTotal
                        ? en
                          ? 'Open HTML'
                          : '打开 HTML 报告'
                        : en
                          ? 'Locate HTML'
                          : '定位 HTML'}
                      <ChevronRight size={12} />
                    </button>
                  )}
                  {task.pdf && (
                    <button
                      className="btn btn--sm"
                      onClick={() =>
                        run(() =>
                          task.importTotal
                            ? app.OpenSurfaceReport(task.id, true)
                            : app.ShowInFolder(task.pdf!),
                        )
                      }
                    >
                      {task.importTotal
                        ? en
                          ? 'Open PDF'
                          : '打开 PDF'
                        : en
                          ? 'Locate PDF'
                          : '定位 PDF'}
                      <ChevronRight size={12} />
                    </button>
                  )}
                  <button
                    className="btn btn--sm"
                    onClick={() => run(() => app.OpenFolder(task.directory))}
                  >
                    <FolderOpen size={13} />
                    {en ? 'Records' : '打开记录目录'}
                  </button>
                </div>
                {!!task.importTotal && (
                  <>
                    <strong role="status">{importStatus(task, en)}</strong>
                    {task.captureDirectory && (
                      <div className="sf-path">
                        <p>{task.captureDirectory}</p>
                        {task.logCoverage && (
                          <p role="status">
                            {
                              {
                                'reported-end': en
                                  ? 'The log reports the endpoint. Coverage is unverified.'
                                  : '日志标记已到终点，实际覆盖率未验证。',
                                unknown: en ? 'Log coverage unknown' : '日志未说明是否完成。',
                                incomplete: en
                                  ? 'Incomplete scan according to the log'
                                  : '日志显示扫描未完成。',
                                conflict: en
                                  ? 'Conflicting scan status in the log'
                                  : '日志中的完成信息相互矛盾。',
                              }[task.logCoverage]
                            }
                          </p>
                        )}
                        {task.captureSHA256 && (
                          <p>
                            {en ? 'Capture index' : '截图索引'} · SHA-256 {task.captureSHA256}
                          </p>
                        )}
                        {task.receiptSHA256 && (
                          <p>
                            {en ? 'Receipt' : '导入回执'} · SHA-256 {task.receiptSHA256}
                          </p>
                        )}
                      </div>
                    )}
                    {task.indexSHA256 && (
                      <div className="sf-path">
                        <p>SHA-256 · {task.indexSHA256}</p>
                        <button
                          className="btn btn--outline"
                          disabled={pending || active}
                          onClick={() =>
                            run(async () => {
                              setVerified('')
                              const result = await app.VerifySurfaceImport(task.id)
                              if (!result.intact || !result.pinned)
                                throw new Error(en ? 'Verification failed' : '归档校验失败')
                              setVerified(task.id)
                            })
                          }
                        >
                          {en ? 'Verify archive' : '核验原件与归档'}
                        </button>
                        {verified === task.id && (
                          <span role="status">
                            {en ? ' Matches the import digest' : ' 与导入时的摘要一致'}
                          </span>
                        )}
                      </div>
                    )}
                    <p>
                      {en
                        ? 'External records are for review only. No devices are scanned or graded.'
                        : '第三方记录仅供核对，未读测设备，不生成原生硬盘等级。'}
                    </p>
                  </>
                )}
                <p className="sf-path">{task.directory}</p>
                {task.state === 'cancelled' &&
                  !task.importTotal &&
                  !task.entries &&
                  !task.batchDirectory &&
                  !task.checkpoint && (
                    <p>
                      {en ? 'No resumable checkpoint is available.' : '未获得可安全继续的断点。'}
                    </p>
                  )}
                {task.error && task.error !== result?.error && (
                  <div role="alert" className="sf-alert">
                    {task.error}
                  </div>
                )}
                {task.state === 'running' && result && result.status !== 'running' && (
                  <p role="status">{en ? 'Saving the report…' : '正在生成报告…'}</p>
                )}
              </div>
            )}
            {archive && (
              <div className="sf-card sf-path">
                <div className="sf-actions">
                  <strong className="sf-path">
                    {en ? 'Saved report' : '历史报告'} · {archive.source}
                  </strong>
                  <button
                    className="btn btn--sm"
                    disabled={pending}
                    onClick={() => exportReport(false)}
                  >
                    {en ? 'Export HTML' : '导出 HTML'}
                  </button>
                  <button
                    className="btn btn--sm"
                    disabled={pending}
                    onClick={() => exportReport(true)}
                  >
                    {en ? 'Export PDF' : '导出 PDF'}
                  </button>
                </div>
                <p>{reportPath}</p>
              </div>
            )}
            {task?.entries && !archive && (
              <SurfaceBatch
                task={task}
                key={task.id}
                locale={locale}
                open={(dir) => run(() => app.OpenFolder(dir))}
              />
            )}
            {result ? (
              <SurfaceDashboard key={result.id} result={result} locale={locale} />
            ) : (
              !task?.entries &&
              !task?.importTotal &&
              active && (
                <div className="sf-card" role="status">
                  {en ? 'Checking the selected source…' : '正在核对检测源…'}
                </div>
              )
            )}
          </>
        )}
      </div>
    </section>
  )
}
