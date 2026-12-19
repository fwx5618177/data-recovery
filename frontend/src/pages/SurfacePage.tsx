import { Button, Checkbox, ErrorAlert, Input } from '../ui'
import React, { useState, useEffect } from 'react'
import {
  Activity,
  Archive,
  ChevronRight,
  FileInput,
  FileSearch,
  FolderOpen,
  Pause,
  Square,
  Play,
  RefreshCw,
  ShieldCheck,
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
  type SurfaceBatchPlan,
  type SurfaceRequest,
  type SurfaceResult,
  type SurfaceLocations,
  type SurfaceTask,
} from '../surface'
import type { WailsApp } from '../types/wails'
import { SurfaceCapture } from './SurfaceCapture'
import { SurfaceBatch } from './SurfaceBatch'
import { SurfaceBatchReview } from './SurfaceBatchReview'
import { SurfaceDashboard } from './SurfaceDashboard'
import { SurfaceMode } from './SurfaceMode'
import { SurfaceHistory } from './SurfaceHistory'
import { SurfaceLocation } from './SurfaceLocation'
import { batchIssue, DeviceActions, SurfaceSources, useBatchSources } from './SurfaceSources'
import { chooseDestination, defaultOutput, rememberFolder, resultFile } from '../surface-history'
import './surface.css'

type Props = {
  app: WailsApp
  locale: Locale
  drives: BackendDrive[]
  refresh: () => Promise<void>
  surface: ReturnType<typeof useSurfaceTask>
  busy: boolean
  requestAdmin?: () => Promise<void>
  requestingAdmin?: boolean
}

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

export function SurfacePage({
  app,
  locale,
  drives,
  refresh,
  surface,
  busy,
  requestAdmin,
  requestingAdmin,
}: Props) {
  const en = locale === 'en'
  const { task, active } = surface
  const [req, setReq] = useState<SurfaceRequest>(() => task?.request ?? newSurfaceRequest())
  const [batch, setBatch] = useState(false)
  const sources = useBatchSources(app)
  const [locations, setLocations] = useState<SurfaceLocations>({})
  const body = React.useRef<HTMLDivElement>(null)
  const [panel, setPanel] = useState<'' | 'history' | 'import' | 'checkpoint' | 'batch'>('')
  const toggle = (name: typeof panel) => {
    setPanel((current) => (current === name ? '' : name))
    setError('')
    body.current?.scrollTo(0, 0)
  }
  const [jobs, setJobs] = useState(1)
  const [review, setReview] = useState<SurfaceBatchPlan | null>(null)
  const [confirmed, setConfirmed] = useState<boolean[]>([])
  const [image, setImage] = useState('')
  const [configuring, setConfiguring] = useState(false)
  const [archive, setArchive] = useState<{
    result: SurfaceResult
    path: string
    screenshots: boolean
  } | null>(null)
  const [health, setHealth] = useState<BackendSmartHealth | null>(null)
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [verified, setVerified] = useState('')
  const [auditPin, setAuditPin] = useState('')
  const [audit, setAudit] = useState<Awaited<ReturnType<WailsApp['AuditSurfaceBatch']>> | null>(
    null,
  )
  const [auditing, setAuditing] = useState(false)
  const [outputIssue, setOutputIssue] = useState('')
  const [refreshCount, setRefreshCount] = useState(0)

  const update = (patch: Partial<SurfaceRequest>) => setReq((current) => ({ ...current, ...patch }))
  useEffect(() => {
    let current = true
    if (app.SurfaceReportLocations)
      void app
        .SurfaceReportLocations()
        .then((dirs) => {
          if (!current) return
          setLocations(dirs)
          setReq((prev) => (prev.output ? prev : { ...prev, output: defaultOutput(dirs) }))
        })
        .catch((e) => {
          if (current) setError(String(e))
        })
    return () => {
      current = false
    }
  }, [app])

  useEffect(() => {
    if (error || surface.error) body.current?.scrollTo(0, 0)
  }, [error, surface.error])
  const reloadDevices = async () => {
    await refresh()
    setRefreshCount((n) => n + 1)
    setHealth(null)
    if (batch) {
      for (const item of sources.choices) if (!item.image) sources.check(item.source)
    }
  }
  const setOutput = (output: string) => {
    chooseDestination(output, locations)
    update({ output })
  }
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
  const loadReport = async (file: string, screenshots = false) => {
    setArchive({ result: await app.LoadSurfaceReport(file), path: file, screenshots })
    setPanel('')
    setConfiguring(false)
  }
  const pickReport = () =>
    run(async () => {
      const file = await app.SelectFile(
        en ? 'Review a saved report' : '查看已保存的读测报告',
        'result.json',
        '*.json',
      )
      if (file) await loadReport(file)
    })
  const attach = (file: string, pdf: boolean) =>
    run(async () => {
      const output = await app.SelectDirectory(
        en ? 'Save the illustrated copy in…' : '选择带图报告的保存位置，下一步选择同一块盘的截图',
      )
      if (!output) return
      const dir = await app.ExportSurfaceScreenshots(file, output, pdf)
      if (dir) {
        rememberFolder(output)
        await app.OpenFolder(dir)
      }
    })
  const exportReport = (reportPath: string, pdf: boolean) =>
    run(async () => {
      const output = await app.SelectDirectory(
        en ? 'Choose a report folder' : '选择离线报告的保存目录',
      )
      if (output) {
        await app.OpenFolder(await app.ExportSurfaceReport(reportPath, output, pdf))
        rememberFolder(output)
      }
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
        setOutput(output)
        setPanel('')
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
      sources.clear()
      setBatch(true)
      setJobs(preview.request.jobs || 1)
      setPanel('')
      setReq({ ...preview.request, output: req.output })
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
      sources.clear()
      setPanel('')
      setReq({ ...options, pdf: req.pdf, output: req.output })
      setArchive(null)
      setConfiguring(true)
    })
  const select = (path: string, isImage: boolean) => {
    setImage(isImage ? path : '')
    setHealth(null)
    update(
      req.resumeFrom
        ? { source: path }
        : {
            source: path,
            serial: '',
            deviceId: undefined,
            requireSmart: !isImage && req.requireSmart,
          },
    )
  }
  const pickImage = () =>
    run(async () => {
      const file = await app.SelectImageFile()
      if (file) {
        if (batch) sources.addImages([file])
        else select(file, true)
      }
    })
  const chooseOutput = () =>
    run(async () => {
      const path = await app.SelectDirectory(
        en ? 'Choose a report folder on another disk' : '选择其他盘上的报告保存目录',
      )
      if (path) setOutput(path)
    })
  const previewSmart = () =>
    run(async () => {
      const snapshot = await app.QueryDiskHealth(req.source)
      setHealth(snapshot)
      if (!req.resumeFrom)
        update({
          serial: req.serial || snapshot.serial || '',
          deviceId: req.deviceId || snapshot.deviceId,
        })
    })
  const start = (request: SurfaceRequest) =>
    run(async () => {
      for (const item of request.targets ?? [request]) {
        const drive = drives.find((d) => d.path === item.source)
        if (drive && (await app.IsSystemDrive(item.source))) {
          if (
            !globalThis.confirm(
              formatDriveLabel(drive, locale) +
                (en
                  ? ' is a system drive. Reading it can slow the system. Continue?'
                  : ' 是系统盘，读测可能导致系统变慢。确认继续吗？'),
            )
          )
            return
        }
      }
      // A later pass opens the device again. Bind its identity before the
      // first pass so an unidentifiable disk never wastes a full read.
      if (
        disk &&
        request.passes > 1 &&
        !request.targets &&
        !request.resumeFrom &&
        !request.serial.trim() &&
        !request.deviceId
      ) {
        const snapshot = await app.QueryDiskHealth(request.source)
        setHealth(snapshot)
        if (!snapshot.serial && !snapshot.deviceId && snapshot.source !== 'identity-conflict') {
          setError(
            en
              ? 'Multiple passes require a stable device ID or serial number. Set passes to 1.'
              : '多轮检测需要核对设备标识或序列号。当前无法取得，请将检测轮数改为 1 轮。',
          )
          return
        }
        const issue = batchIssue(
          { source: request.source, health: snapshot },
          [],
          drives,
          request.requireSmart,
          en,
        )
        if (issue) {
          setError(issue)
          return
        }
        request = { ...request, serial: snapshot.serial || '', deviceId: snapshot.deviceId }
      }
      if (await surface.start(request)) {
        setPanel('')
        setArchive(null)
        setConfiguring(false)
      }
    })
  const reset = () => {
    setPanel('')
    setReview(null)
    setConfirmed([])
    setHealth(null)
    setArchive(null)
    setError('')
    setImage('')
    setBatch(false)
    sources.clear()
    setReq({ ...newSurfaceRequest(), output: req.output, pdf: req.pdf })
    setConfiguring(true)
  }
  const disks = drives.filter((d) => d.driveType !== 'dev-placeholder')
  const disk = disks.find((d) => d.path === req.source)
  const form = !active && (configuring || (!archive && !task))
  const result = archive?.result ?? task?.result
  useEffect(() => {
    if (!form || pending || review || panel) return
    return window.runtime?.EventsOn('files:dropped', (paths) => {
      if (!Array.isArray(paths) || typeof paths[0] !== 'string') return
      if (
        paths.every((path) => typeof path === 'string' && /\.(img|raw|dd|iso|bin|001)$/i.test(path))
      ) {
        if (!batch) select(paths[0], true)
        else if (paths.length + sources.choices.length > 64)
          setError(en ? 'Select up to 64 sources' : '每批最多选择 64 个来源')
        else sources.addImages(paths)
      } else setError(en ? 'Select a raw image file' : '拖入时请选择原始盘镜像')
    })
  }, [form, pending, req.resumeFrom, batch, req.requireSmart, review, panel, sources.choices])

  // Validate only explicitly selected devices. Loading an old batch must
  // never probe paths from a report or require offline disks to be present.
  const devicePaths = JSON.stringify(
    !form || review
      ? []
      : batch
        ? sources.choices.filter((item) => !item.image).map((item) => item.source)
        : disk
          ? [disk.path]
          : [],
  )
  useEffect(() => {
    setOutputIssue('')
    const paths = JSON.parse(devicePaths) as string[]
    if (!paths.length || !req.output || !app.CheckSurfaceOutput) return
    let current = true
    void app.CheckSurfaceOutput(paths, req.output).catch((e) => {
      if (current) setOutputIssue(String(e))
    })
    return () => {
      current = false
    }
  }, [app, devicePaths, req.output, refreshCount])

  const smart = health && adaptSmartHealth(health, disk ? formatDriveLabel(disk, locale) : '')
  const serialMismatch = !!(
    health &&
    ((req.serial.trim() && health.serial?.trim() !== req.serial.trim()) ||
      (req.deviceId && health.deviceId !== req.deviceId))
  )
  const missingRequiredSmart = !!(health && req.requireSmart && !health.available)
  const unsafe =
    serialMismatch ||
    missingRequiredSmart ||
    smart?.healthSeverity === 'critical' ||
    health?.source === 'identity-conflict'
  const selected = review
    ? confirmedTargets(review.sources, confirmed)
    : sources.choices.some((item) => batchIssue(item, sources.choices, disks, req.requireSmart, en))
      ? null
      : sources.choices.map(({ source, health }) => ({
          source,
          serial: health?.serial?.trim() ?? '',
          ...(health?.deviceId ? { deviceId: health.deviceId } : {}),
        }))
  const switchBatch = (enabled: boolean) => {
    setBatch(enabled)
    sources.clear()
    if (enabled) {
      if (disk) sources.check(disk.path)
      if (image) sources.addImages([image])
    }
    setHealth(null)
    setImage('')
    update({ source: '', serial: '', deviceId: undefined, attachScreenshots: false })
  }
  const canStart =
    !panel &&
    !pending &&
    !busy &&
    !unsafe &&
    !outputIssue &&
    !!req.output &&
    (batch ? !!selected && selected.length >= (review ? 1 : 2) && !req.source : !!(disk || image))
  const resuming = !!req.resumeFrom || !!review
  function startHint() {
    if (busy) return en ? 'Wait for the file task to finish' : '请等待文件扫描或恢复任务结束'
    if (outputIssue)
      return en ? 'Choose a folder on a different physical disk' : '请改选未参与检测的硬盘保存报告'
    if (!req.output) return en ? 'Choose a report folder' : '请选择报告保存位置'
    if (review && !selected) return en ? 'Confirm all sources' : '请逐项核对原批次来源'
    if (batch && !review && sources.choices.length < 2)
      return en ? 'Select at least two sources' : '请至少选择两个来源'
    if (batch && !selected) return en ? 'Check the selected sources' : '请查看所选设备的核对结果'
    if (!batch && !disk && !image) return en ? 'Select a disk or image' : '请选择硬盘、分区或镜像'
    if (unsafe)
      return en ? 'Check device health and serial number' : '请核对设备标识和 SMART 健康状态'
    return (en ? 'Save to ' : '保存到 ') + req.output
  }
  const destination = (
    <SurfaceLocation
      en={en}
      locations={locations}
      output={req.output}
      pdf={req.pdf}
      setOutput={setOutput}
      chooseOutput={chooseOutput}
      setPDF={(pdf) => update({ pdf })}
    />
  )
  const configure = (
    <Button size="small" onClick={reset} disabled={pending}>
      <RefreshCw size={13} />
      {en ? 'New test' : '新建检测'}
    </Button>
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
              <Button
                size="small"
                aria-expanded={panel === 'history'}
                onClick={() => toggle('history')}
                disabled={pending}
              >
                <FileSearch size={13} />
                {en ? 'Report history' : '查看历史报告'}
              </Button>
              <Button
                size="small"
                aria-expanded={panel === 'import'}
                onClick={() => toggle('import')}
                disabled={pending || busy}
              >
                <FileInput size={13} />
                {en ? 'Import HD Tune / Victoria' : '导入 HD Tune / Victoria'}
              </Button>
              <Button
                size="small"
                aria-expanded={panel === 'checkpoint'}
                onClick={() => toggle('checkpoint')}
                disabled={pending}
              >
                <Archive size={13} />
                {en ? 'Load checkpoint' : '载入断点'}
              </Button>
              <Button
                size="small"
                aria-expanded={panel === 'batch'}
                onClick={() => toggle('batch')}
                disabled={pending}
              >
                <FolderOpen size={13} />
                {en ? 'Load batch' : '载入原批次'}
              </Button>
              {(!form || resuming) && configure}
            </>
          )}
          {task?.state === 'running' && (
            <>
              {!task.importTotal && (
                <Button
                  size="small"
                  disabled={pending}
                  onClick={() => run(() => app.PauseSurfaceTask(task.id, !task.paused))}
                >
                  {task.paused ? <Play size={13} /> : <Pause size={13} />}
                  {task.paused ? (en ? 'Continue' : '继续读测') : en ? 'Pause' : '暂停'}
                </Button>
              )}
              <Button color="danger" size="small" onClick={surface.stop}>
                <Square size={13} />
                {task.importTotal
                  ? en
                    ? 'Stop import'
                    : '停止导入'
                  : en
                    ? 'Stop & save'
                    : '停止并保存断点'}
              </Button>
            </>
          )}
          {task?.state === 'stopping' && <span role="status">{en ? 'Saving…' : '正在保存…'}</span>}
        </div>
      </header>
      <div className="sf-body" ref={body}>
        {(error || surface.error) && <ErrorAlert>{error || surface.error}</ErrorAlert>}
        {!active && panel === 'history' && (
          <SurfaceHistory
            en={en}
            app={app}
            locations={locations}
            output={req.output}
            pending={pending}
            run={run}
            openReport={(file, screenshots) => run(() => loadReport(file, screenshots))}
            pickReport={pickReport}
          />
        )}
        {!active && panel === 'import' && (
          <fieldset disabled={pending || busy} className="sf-card">
            <h2>{en ? 'Create a report from existing records' : '用已有截图或日志生成报告'}</h2>
            <p>
              {en
                ? 'Choose screenshots or logs saved from HD Tune or Victoria. This creates a separate report without scanning the disk or assigning a grade.'
                : '选择 HD Tune 或 Victoria 保存的截图、扫描日志，单独生成一份报告。导入不会重新扫盘，也不会给硬盘定级。'}
            </p>
            <p>
              {en
                ? 'Select up to 256 PNG, JPEG, TXT, LOG, CSV or JSON files.'
                : '可多选 PNG、JPEG、TXT、LOG、CSV、JSON 文件，最多 256 份。'}
            </p>
            {destination}
            <Button variant="solid" size="small" onClick={importReports}>
              {en ? 'Choose files and import' : '选择文件并导入'}
            </Button>
          </fieldset>
        )}
        {!active && panel === 'checkpoint' && (
          <article className="sf-card">
            <h2>{en ? 'Resume one interrupted test' : '继续上次中断的单盘检测'}</h2>
            <p>
              {en
                ? 'Open progress.json in the numbered drive folder. Reselect the original drive or image and confirm the report location. The saved settings are reused.'
                : '打开原报告目录下的单盘文件夹（如 001），选择 progress.json，再选回原硬盘或镜像。核对保存位置后，从上次停下的地方继续。'}
            </p>
            <Button size="small" disabled={pending} onClick={pickCheckpoint}>
              {en ? 'Select progress.json' : '选择 progress.json'}
            </Button>
          </article>
        )}
        {!active && panel === 'batch' && (
          <article className="sf-card">
            <h2>{en ? 'Resume an interrupted batch' : '继续上次中断的整批检测'}</h2>
            <p>
              {en
                ? 'Select the original folder containing plan.json. Confirm each source. Completed results are reused and unfinished tests continue in a new folder.'
                : '选择含 plan.json 的原批次目录，逐盘核对来源。已测完的盘沿用原结果，未完成的盘按原计划继续。新结果另存，不覆盖旧记录。'}
            </p>
            <Button size="small" disabled={pending} onClick={() => pickBatch()}>
              {en ? 'Select batch folder' : '选择原批次目录'}
            </Button>
          </article>
        )}
        {!active && !panel && (
          <SurfaceCapture
            destination={destination}
            pdf={req.pdf}
            output={req.output}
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
        {!active && !panel && (
          <details className="sf-card">
            <summary>
              {en ? 'Verify native reports and block logs' : '核验原生扫盘报告和逐块日志'}
            </summary>
            <p>
              {en
                ? 'Check whether a saved report agrees with its results and per-block read logs. This does not rescan the disk or reassess its health.'
                : '用来检查报告与原始读测结果、逐块日志是否一致，发现文件缺失或记录不符。核验只读取已保存的文件，无需连接原盘，也不会重新扫盘。'}
            </p>
            <p>
              {en
                ? 'Select the finished batch folder containing task.json, index.json and the numbered subfolders. Keep the original files together. A PDF, the 001 subfolder or a third-party report alone is insufficient.'
                : '选择本软件检测结束后生成的整批目录，里面应有 task.json、index.json 和 001 等编号子目录。请保留目录结构和原文件。单独的 PDF、001 子目录或第三方截图无法用于此项核验。'}
            </p>
            <p>
              {en
                ? 'The result shows the file count, warnings and a SHA-256 digest, or explains a mismatch. Leave this field blank the first time and save the digest separately. Supply that copy later to check for changes.'
                : '核验后会显示检查结果、文件数量、异常提示和 SHA-256 摘要。首次请留空，把生成的摘要另存一份。下次填入这份摘要，才能判断文件与上次相比是否发生变化。'}
            </p>
            <div className="sf-actions">
              <Input
                type="text"
                aria-label={en ? 'Expected SHA-256' : '原报告 SHA-256'}
                placeholder={en ? 'Optional SHA-256' : '可选的 SHA-256 摘要'}
                maxLength={64}
                disabled={pending}
                value={auditPin}
                onChange={(e) => {
                  setAuditPin(e.target.value)
                  setAudit(null)
                }}
              />
              {task &&
                !task.importTotal &&
                (task.state === 'completed' || task.state === 'failed') && (
                  <Button size="small" disabled={pending} onClick={() => checkBatch(true)}>
                    {en ? 'Verify current batch' : '核验本次检测'}
                  </Button>
                )}
              <Button size="small" disabled={pending} onClick={() => checkBatch(false)}>
                {en ? 'Select batch' : '选择历史批次核验'}
              </Button>
              {auditing && (
                <Button
                  size="small"
                  onClick={() => void app.StopSurfaceAudit().catch((e) => setError(String(e)))}
                >
                  {en ? 'Cancel verification' : '取消核验'}
                </Button>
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
        {!active && panel ? (
          <div className="sf-actions sf-submit">
            <Button size="small" onClick={() => setPanel('')} disabled={pending}>
              {en ? 'Back' : '返回扫盘与定级'}
            </Button>
          </div>
        ) : form ? (
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (!canStart) return
              if (!batch) start(req)
              else if (selected)
                start({
                  ...req,
                  source: '',
                  serial: '',
                  attachScreenshots: false,
                  targets: selected,
                  jobs,
                })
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
                  <Checkbox checked={batch} onChange={(checked) => switchBatch(checked)}>
                    {en ? 'Batch test' : '批量检测'}
                  </Checkbox>
                )}
                {batch && (
                  <label>
                    {en ? 'Concurrent tests' : '同时检测盘数'}{' '}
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
                  <Checkbox
                    checked={req.requireSmart}
                    disabled={resuming}
                    onChange={(checked) => update({ requireSmart: checked })}
                  >
                    {en ? 'Require SMART on devices' : '实体盘缺少 SMART 时停止'}
                  </Checkbox>
                )}
              </div>
              {!review && (
                <p>
                  {en
                    ? 'Choose a physical disk to test the entire disk, or a volume for just that partition. Select image opens a raw disk copy (.img, .dd, .raw) and checks only the file.'
                    : '检查整块硬盘，选“物理磁盘”。只检查一个分区，选对应盘符。“选择镜像”用于读取之前克隆的磁盘文件（如 .img、.dd、.raw），只检查这份副本。'}
                </p>
              )}
              {review ? (
                <SurfaceBatchReview
                  locale={locale}
                  sources={review.sources}
                  confirmed={confirmed}
                  onConfirm={setConfirmed}
                />
              ) : batch ? (
                <SurfaceSources
                  batch={sources}
                  disks={disks}
                  locale={locale}
                  requireSmart={req.requireSmart}
                  pickImage={pickImage}
                  refresh={() => run(reloadDevices)}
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
                    <DeviceActions
                      en={en}
                      refresh={() => run(reloadDevices)}
                      pickImage={pickImage}
                    />
                  </div>
                  {image && <p className="sf-path">{image}</p>}
                  {disk && (
                    <>
                      <div className="sf-actions">
                        <Button type="button" size="small" onClick={previewSmart}>
                          <ShieldCheck size={14} />
                          {en ? 'Check SMART' : '预查 SMART'}
                        </Button>
                        <Input
                          type="text"
                          placeholder={
                            en ? 'Expected serial (optional)' : '预期序列号（可选，预查时自动填入）'
                          }
                          aria-label={en ? 'Expected serial' : '预期序列号'}
                          value={req.serial}
                          disabled={resuming}
                          onChange={(e) => update({ serial: e.target.value })}
                        />
                        {!batch && (
                          <Checkbox
                            checked={req.requireSmart}
                            disabled={resuming}
                            onChange={(checked) => update({ requireSmart: checked })}
                          >
                            {en ? 'Require SMART' : '缺少 SMART 时停止'}
                          </Checkbox>
                        )}
                      </div>
                      {smart && (
                        <p className={unsafe ? 'sf-alert' : ''}>
                          <strong>
                            {[
                              smart.model,
                              health?.serial,
                              health?.temperature ? smart.temperatureText : '',
                            ]
                              .filter(Boolean)
                              .join(' · ')}
                          </strong>
                          {' · '}
                          {smart.available ? (
                            <>
                              {smart.healthLabel} {smart.notes}
                            </>
                          ) : health?.source === 'identity-conflict' ? (
                            en ? (
                              'Device identity conflict. Check the drive.'
                            ) : (
                              '设备标识冲突，请重新核对硬盘。'
                            )
                          ) : (
                            <>
                              {en ? 'SMART unavailable. ' : '未读到 SMART。'}
                              {!en && health?.source !== 'unavailable' && health?.notes}
                              {!missingRequiredSmart &&
                                !serialMismatch &&
                                (en
                                  ? ' You can still run a read-only test. Read speed and errors alone cannot establish health.'
                                  : ' 仍可只读检测，查看读取速度和坏块。仅凭读测结果无法判定硬盘健康。')}
                            </>
                          )}
                          {disk.driveType === 'logical' &&
                            (en
                              ? ' This test covers this volume only. Select the physical disk for grading.'
                              : ' 当前只检查该分区。要给整块硬盘定级，请选择物理磁盘。')}
                          {serialMismatch && (
                            <strong role="alert">
                              {en
                                ? ' Cannot verify the expected serial. Check the selected source.'
                                : ' 设备标识或序列号与上次核对不符，请重新选择检测源。'}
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
                  {image && (
                    <p>
                      {en
                        ? 'The image cannot establish the original disk’s health. Its grade stays UNKNOWN.'
                        : '镜像读速取决于存放副本的设备，原盘健康等级显示为 UNKNOWN。'}
                    </p>
                  )}
                </>
              )}
              {requestAdmin && devicePaths !== '[]' && (
                <div className="sf-actions">
                  <p>
                    {en
                      ? 'Windows may require administrator access for raw reads. Reopening closes this window. Select your drives again after authorization.'
                      : 'Windows 读取物理磁盘或分区可能需要管理员权限。授权后会重新打开软件，请重新选盘。'}
                  </p>
                  <Button
                    size="small"
                    type="button"
                    disabled={busy || requestingAdmin}
                    onClick={requestAdmin}
                  >
                    {en ? 'Reopen as administrator' : '以管理员身份重新打开'}
                  </Button>
                </div>
              )}
            </fieldset>
            <SurfaceMode req={req} en={en} disabled={resuming || pending} update={update} />
            <fieldset className="sf-card" disabled={pending}>
              <h2>{en ? 'Report location' : '报告保存位置'}</h2>
              {destination}
              {!batch && (
                <Checkbox
                  className="sf-check"
                  checked={!!req.attachScreenshots}
                  onChange={(checked) => update({ attachScreenshots: checked })}
                >
                  {en ? 'Include HD Tune / Victoria screenshots' : '附上 HD Tune / Victoria 截图'}
                </Checkbox>
              )}
              <p>
                {batch
                  ? en
                    ? 'When the batch finishes, select a drive and attach its screenshots separately.'
                    : '批量检测完成后，选择对应的硬盘，再逐盘添加截图，避免把截图附错盘。'
                  : en
                    ? 'The built-in test does not launch HD Tune. Check the box to choose up to 8 PNG or JPEG images when you start. The illustrated copy is saved alongside the original.'
                    : '内置扫盘不会启动 HD Tune。勾选后，点击开始时选择同一块盘的 PNG 或 JPEG 截图（最多 8 张），带图报告和原报告一起保存。'}
              </p>
              <p>
                {en
                  ? 'Imports use the same folder and PDF setting.'
                  : '导入 HD Tune / Victoria 时沿用此目录和 PDF 设置。'}
              </p>
              {outputIssue && <ErrorAlert>{outputIssue}</ErrorAlert>}
            </fieldset>
            <div className="sf-actions sf-submit sf-startbar">
              <span className="sf-path" role="status">
                {startHint()}
              </span>
              <Button variant="solid" disabled={!canStart} type="submit">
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
              </Button>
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
                    <Button
                      variant="solid"
                      size="small"
                      disabled={busy || pending}
                      onClick={() => pickBatch(task.batchDirectory || task.directory)}
                    >
                      <Play size={13} /> {en ? 'Review and resume batch' : '核对并续扫整批'}
                    </Button>
                  )}
                  {task.checkpoint && (
                    <Button
                      variant="solid"
                      size="small"
                      disabled={busy || pending}
                      onClick={() => start({ ...task.request, resumeFrom: task.checkpoint! })}
                    >
                      <Play size={13} /> {en ? 'Resume' : '从断点继续'}
                    </Button>
                  )}
                  {!!task.screenshotCount && (
                    <strong role="status">
                      {en ? 'Screenshots attached' : '已附截图'} · {task.screenshotCount}
                    </strong>
                  )}
                  {!active && task.result && task.report && !task.entries && (
                    <Button
                      size="small"
                      disabled={pending}
                      onClick={() => attach(resultFile(task.directory), task.request.pdf)}
                    >
                      {en ? 'Export with screenshots' : '添加截图并另存'}
                    </Button>
                  )}
                  {task.report && (
                    <Button
                      size="small"
                      onClick={() =>
                        run(() =>
                          task.importTotal || task.screenshotCount
                            ? app.OpenSurfaceReport(task.id, false)
                            : app.ShowInFolder(task.report!),
                        )
                      }
                    >
                      {task.screenshotCount
                        ? en
                          ? 'Open illustrated HTML'
                          : '打开带图 HTML'
                        : task.importTotal
                          ? en
                            ? 'Open HTML'
                            : '打开 HTML 报告'
                          : en
                            ? 'Locate HTML'
                            : '定位 HTML'}
                      <ChevronRight size={12} />
                    </Button>
                  )}
                  {task.pdf && (
                    <Button
                      size="small"
                      onClick={() =>
                        run(() =>
                          task.importTotal || task.screenshotCount
                            ? app.OpenSurfaceReport(task.id, true)
                            : app.ShowInFolder(task.pdf!),
                        )
                      }
                    >
                      {task.screenshotCount
                        ? en
                          ? 'Open illustrated PDF'
                          : '打开带图 PDF'
                        : task.importTotal
                          ? en
                            ? 'Open PDF'
                            : '打开 PDF'
                          : en
                            ? 'Locate PDF'
                            : '定位 PDF'}
                      <ChevronRight size={12} />
                    </Button>
                  )}
                  <Button size="small" onClick={() => run(() => app.OpenFolder(task.directory))}>
                    <FolderOpen size={13} />
                    {en ? 'Records' : '打开记录目录'}
                  </Button>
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
                        <Button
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
                        </Button>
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
                  <ErrorAlert>{task.error}</ErrorAlert>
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
                    {en ? 'Saved report' : '历史报告'} · {archive.result.source}
                  </strong>
                  <Button
                    size="small"
                    disabled={pending}
                    onClick={() => attach(archive.path, false)}
                  >
                    {en ? 'Select screenshots for HTML' : '选图另存 HTML'}
                  </Button>
                  <Button
                    size="small"
                    disabled={pending}
                    onClick={() => attach(archive.path, true)}
                  >
                    {en ? 'Select screenshots for PDF' : '选图另存 PDF'}
                  </Button>
                  <Button
                    size="small"
                    disabled={pending}
                    onClick={() => exportReport(archive.path, false)}
                  >
                    {en ? 'Export HTML' : '导出 HTML'}
                  </Button>
                  <Button
                    size="small"
                    disabled={pending}
                    onClick={() => exportReport(archive.path, true)}
                  >
                    {en ? 'Export PDF' : '导出 PDF'}
                  </Button>
                </div>
                <p>{archive.path}</p>
                {archive.screenshots && (
                  <p>
                    {en
                      ? 'Export keeps the screenshots in the matching illustrated HTML file. To replace them, select new screenshots.'
                      : '导出时会核验同目录的带图 HTML，保留其中的截图。选择新截图可另存一份，不会改动原报告。'}
                  </p>
                )}
              </div>
            )}
            {task?.entries && !archive && (
              <SurfaceBatch
                task={task}
                key={task.id}
                locale={locale}
                attach={(dir) => attach(resultFile(dir), task.request.pdf)}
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
