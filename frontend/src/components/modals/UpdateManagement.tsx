import { useEffect, useState, type FormEvent } from 'react'
import { Copy, RotateCcw } from 'lucide-react'
import type { UpdateMode, UpdatePreferences, UpdateStatus, WailsApp } from '../../types/wails'
import { toast } from '../../toast'

const modes: Record<UpdateMode, [string, string]> = {
  silent: ['下次启动时安装', 'Install at next launch'],
  idle: ['空闲时安装', 'Install when idle'],
  download: ['只下载，手动安装', 'Download, then install manually'],
  notify: ['仅通知', 'Notify only'],
  off: ['不自动检查', 'Manual checks only'],
}

const recent: Record<NonNullable<UpdateStatus['lastInstall']>['status'], [string, string]> = {
  installing: ['正在安装', 'Installing'],
  installed: ['安装成功', 'Installed'],
  failed: ['安装失败', 'Installation failed'],
  'rolled-back': ['新版启动失败，已自动还原', 'Startup failed. Previous version restored.'],
  'rollback-failed': [
    '自动还原失败，请核查备份并手动安装',
    'Restore failed. Check the backup and reinstall manually.',
  ],
}

export function validPreferences(p: { mode: string; channel: string; intervalMinutes: number }) {
  return (
    Number.isInteger(p.intervalMinutes) &&
    p.intervalMinutes >= 15 &&
    p.intervalMinutes <= 10080 &&
    Object.hasOwn(modes, p.mode) &&
    ['stable', 'beta', 'canary'].includes(p.channel)
  )
}

export function rollbackConfirmation(en: boolean, version?: string) {
  if (version)
    return en
      ? `Download ${version} from the signed release repository, verify the signature, install and restart? Save your work first.`
      : `是否从签名发布仓库下载 ${version}，验签后安装并重启应用？请先保存当前工作。`
  return en
    ? 'Close the app and install the previous verified release from this device? Save your work first.'
    : '是否关闭应用并安装本机上一份已验证版本？请先保存当前工作。'
}

export function UpdateManagement({ app, en }: { app: WailsApp | null; en: boolean }) {
  const [status, setStatus] = useState<UpdateStatus>()
  const [draft, setDraft] = useState<UpdatePreferences>()
  const [working, setWorking] = useState(false)
  const [error, setError] = useState('')
  const [reveal, setReveal] = useState(false)
  const [reload, refresh] = useState(0)

  useEffect(() => {
    if (!app?.GetUpdateStatus) return
    let active = true
    setError('')
    app
      .GetUpdateStatus()
      .then((value) => {
        if (!active) return
        setStatus(value)
        setDraft(value.settings)
      })
      .catch((e) => {
        if (active) setError(String(e))
      })
    return () => {
      active = false
    }
  }, [app, reload])

  if (!app?.GetUpdateStatus) return null
  if (!status || !draft)
    return (
      <div className="update-panel">
        {error ? (
          <>
            <p role="alert">{error}</p>
            <button className="btn btn--sm" onClick={() => refresh((n) => n + 1)}>
              {en ? 'Retry' : '重试'}
            </button>
          </>
        ) : en ? (
          'Loading update settings…'
        ) : (
          '正在读取更新设置…'
        )}
      </div>
    )

  const lang = en ? 1 : 0
  const change = (patch: Partial<UpdatePreferences>) => {
    setDraft({ ...draft, ...patch })
    setError('')
  }
  const channelChanged = draft.channel !== status.settings.channel
  const changed =
    channelChanged ||
    draft.mode !== status.settings.mode ||
    draft.telemetry !== status.settings.telemetry ||
    draft.intervalMinutes !== status.settings.intervalMinutes
  const last = status.lastInstall
  const save = async (e: FormEvent) => {
    e.preventDefault()
    if (working || !validPreferences(draft)) return
    setError('')
    setWorking(true)
    try {
      await app.SetUpdateSettings(draft)
      setStatus({ ...status, settings: draft })
      toast.success(en ? 'Update settings saved' : '已保存更新设置')
      refresh((n) => n + 1)
    } catch (e) {
      setError(String(e))
    } finally {
      setWorking(false)
    }
  }
  const discardInvalid = async () => {
    if (working || changed) return
    setWorking(true)
    setError('')
    try {
      await app.CancelPendingUpdate()
      refresh((n) => n + 1)
    } catch (e) {
      setError(String(e))
    } finally {
      setWorking(false)
    }
  }
  const rollback = async () => {
    if (
      !status.rollbackAvailable ||
      !window.confirm(rollbackConfirmation(en, status.rollbackDownload))
    )
      return
    setWorking(true)
    setError('')
    try {
      await app.RollbackUpdate()
    } catch (e) {
      setError(String(e))
      setWorking(false)
    }
  }
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(status.deviceId)
      toast.success(en ? 'Installation ID copied' : '已复制安装 ID')
    } catch {
      setReveal(true)
      setError(en ? 'Select and copy the ID manually.' : '请选中安装 ID 手动复制。')
    }
  }

  return (
    <form onSubmit={save} className="update-panel" aria-label={en ? 'Update settings' : '更新管理'}>
      <div className="update-panel__title">
        <strong>{en ? 'Update settings' : '更新管理'}</strong>
        <span>
          {status.managed
            ? en
              ? 'Managed rollout'
              : '受控发布'
            : en
              ? 'GitHub Releases'
              : 'GitHub 发布页'}
        </span>
      </div>
      {status.disabled && (
        <p className="update-panel__alert">
          {en
            ? 'Automatic updates are disabled in the launch environment.'
            : '当前启动环境已禁用自动更新。'}
        </p>
      )}
      <div className="update-panel__fields">
        <label>
          {en ? 'Mode' : '更新方式'}
          <select
            disabled={working}
            value={draft.mode}
            onChange={(e) => change({ mode: e.target.value as UpdateMode })}
          >
            {Object.entries(modes).map(([key, label]) => (
              <option key={key} value={key}>
                {label[lang]}
              </option>
            ))}
          </select>
        </label>
        <label>
          {en ? 'Channel' : '发布渠道'}
          <select
            disabled={working}
            value={draft.channel}
            onChange={(e) => change({ channel: e.target.value as UpdatePreferences['channel'] })}
          >
            <option value="stable">{en ? 'Stable' : '稳定版'}</option>
            <option value="beta">{en ? 'Beta' : '测试版'}</option>
            <option value="canary">{en ? 'Canary' : '先行版'}</option>
          </select>
        </label>
        <label>
          {en ? 'Interval (min)' : '检查间隔（分钟）'}
          <input
            type="number"
            min={15}
            max={10080}
            required
            step="1"
            disabled={working}
            value={Number.isNaN(draft.intervalMinutes) ? '' : draft.intervalMinutes}
            onChange={(e) => change({ intervalMinutes: e.target.valueAsNumber })}
          />
        </label>
      </div>
      {draft.mode === 'idle' && (
        <p>
          {en
            ? 'Installs after 15 minutes without input and no active tasks, or at next launch.'
            : '连续 15 分钟无输入且没有运行中的任务时安装，也可在下次启动时安装。'}
        </p>
      )}
      {draft.mode === 'silent' && (
        <p>
          {en
            ? 'Automatically downloads a verified package for the next launch.'
            : '自动下载并验证安装包，下次启动时安装。'}
        </p>
      )}
      {channelChanged && (
        <p className="update-panel__alert">
          {en
            ? 'Switching channels clears the pending installation.'
            : '切换渠道会取消待安装版本。'}
        </p>
      )}
      {!validPreferences(draft) && (
        <p role="alert">
          {en ? 'Enter 15 to 10,080 whole minutes.' : '请填写 15 至 10080 之间的整数分钟。'}
        </p>
      )}
      <label className="update-panel__telemetry">
        <input
          type="checkbox"
          disabled={!status.managed || working}
          checked={draft.telemetry}
          onChange={(e) => change({ telemetry: e.target.checked })}
        />
        {en ? 'Share update outcomes' : '发送更新结果统计'}
      </label>
      <p>
        {status.managed
          ? en
            ? 'Optional reports include the version, channel, product and outcome. They exclude file content, paths and installation ID.'
            : '可选统计包含版本、渠道、产品及更新结果，不含文件内容、路径和安装 ID。'
          : en
            ? 'This build has no update statistics service.'
            : '当前构建未配置更新统计服务。'}
      </p>
      <div className="update-panel__id">
        <span>{en ? 'Installation ID' : '安装 ID'}</span>
        <code>
          {reveal ? status.deviceId : status.deviceId.slice(0, 8) + '…' + status.deviceId.slice(-6)}
        </code>
        <button
          type="button"
          className="btn btn--ghost btn--sm"
          onClick={() => setReveal((v) => !v)}
        >
          {reveal ? (en ? 'Hide' : '隐藏') : en ? 'Show' : '显示'}
        </button>
        <button
          type="button"
          className="btn btn--ghost btn--sm"
          onClick={copy}
          aria-label={en ? 'Copy installation ID' : '复制安装 ID'}
        >
          <Copy size={12} />
        </button>
      </div>
      {status.pendingInvalid && (
        <div role="alert">
          <p>
            {en
              ? 'The pending update failed verification. Clear it and check again.'
              : '待安装更新未通过验证。请清除记录后重新检查。'}
          </p>
          <button
            type="button"
            className="btn btn--sm"
            onClick={discardInvalid}
            disabled={working || changed}
          >
            {en ? 'Clear invalid update' : '清除无效更新'}
          </button>
        </div>
      )}
      {last && (
        <p>
          {recent[last.status]?.[lang] ?? last.status} · {last.previousVersion} → {last.version} ·{' '}
          {new Date(last.time).toLocaleString(en ? 'en' : 'zh-CN')}
        </p>
      )}
      {error && <p role="alert">{error}</p>}
      <div className="update-panel__actions">
        <button
          type="button"
          className="btn btn--sm"
          disabled={working || !status.rollbackAvailable || changed}
          onClick={rollback}
        >
          <RotateCcw size={12} />
          {en ? 'Roll back' : '回退上一版本'}
        </button>
        <button
          type="submit"
          className="btn btn--primary btn--sm"
          disabled={working || !changed || !validPreferences(draft)}
        >
          {en ? 'Save settings' : '保存设置'}
        </button>
      </div>
      {status.rollbackAvailable && status.rollbackDownload && (
        <p>
          {en
            ? `Rollback requires downloading ${status.rollbackDownload} from the signed release repository.`
            : `回退需从签名发布仓库下载 ${status.rollbackDownload}。`}
        </p>
      )}
      {!status.rollbackAvailable && (
        <p>
          {en
            ? 'No earlier signed package is available on this device.'
            : '本机暂无可用于回退的历史签名包。'}
        </p>
      )}
    </form>
  )
}
