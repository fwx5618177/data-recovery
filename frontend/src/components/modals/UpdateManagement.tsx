import { updateErrorMessage } from '../../updates'
import { Button } from '../../ui'
import { useEffect, useState } from 'react'
import { RotateCcw } from 'lucide-react'
import type { UpdateStatus, WailsApp } from '../../types/wails'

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
  const [working, setWorking] = useState(false)
  const [error, setError] = useState('')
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
      })
      .catch((e) => {
        if (active) setError(updateErrorMessage(e, en))
      })
    return () => {
      active = false
    }
  }, [app, reload, en])

  if (!app?.GetUpdateStatus) return null
  if (!status)
    return (
      <div className="update-panel">
        {error ? (
          <>
            <p role="alert">{error}</p>
            <Button size="small" onClick={() => refresh((n) => n + 1)}>
              {en ? 'Retry' : '重试'}
            </Button>
          </>
        ) : en ? (
          'Loading update history…'
        ) : (
          '正在读取更新记录…'
        )}
      </div>
    )

  const lang = en ? 1 : 0
  const last = status.lastInstall
  const discardInvalid = async () => {
    if (working) return
    setWorking(true)
    setError('')
    try {
      await app.CancelPendingUpdate()
      refresh((n) => n + 1)
    } catch (e) {
      setError(updateErrorMessage(e, en))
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
      setError(updateErrorMessage(e, en))
      setWorking(false)
    }
  }
  if (!last && !status.pendingInvalid && !status.rollbackAvailable && !error) return null

  return (
    <section className="update-panel" aria-label={en ? 'Update history' : '更新记录'}>
      <strong>{en ? 'Update history' : '更新记录'}</strong>
      {status.pendingInvalid && (
        <div role="alert">
          <p>
            {en
              ? 'The pending update failed verification. Clear it and check again.'
              : '待安装更新未通过验证。请清除记录后重新检查。'}
          </p>
          <Button type="button" size="small" onClick={discardInvalid} disabled={working}>
            {en ? 'Clear invalid update' : '清除无效更新'}
          </Button>
        </div>
      )}
      {last && (
        <p>
          {recent[last.status]?.[lang] ?? last.status} · {last.previousVersion} → {last.version} ·{' '}
          {new Date(last.time).toLocaleString(en ? 'en' : 'zh-CN')}
        </p>
      )}
      {error && <p role="alert">{error}</p>}
      {status.rollbackAvailable && (
        <div className="update-panel__actions">
          <Button
            type="button"
            size="small"
            disabled={working || !status.rollbackAvailable}
            onClick={rollback}
          >
            <RotateCcw size={12} />
            {en ? 'Roll back' : '回退上一版本'}
          </Button>
        </div>
      )}
      {status.rollbackAvailable && status.rollbackDownload && (
        <p>
          {en
            ? `Rollback requires downloading ${status.rollbackDownload} from the signed release repository.`
            : `回退需从签名发布仓库下载 ${status.rollbackDownload}。`}
        </p>
      )}
    </section>
  )
}
