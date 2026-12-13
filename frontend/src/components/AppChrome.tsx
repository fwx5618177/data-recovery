import React from 'react'
import type { Locale } from '../catalog'
import { releasePage, type UpdateState } from '../updates'
export { pickAssetForPlatform } from '../updates'

/**
 * CloseConfirmModal v2.8.16: 关闭按钮二次确认
 * 防扫描跑到一半被误关。
 */
export function CloseConfirmModal({
  scanActive,
  onMinimize,
  onExit,
  onCancel,
}: {
  scanActive: boolean
  onMinimize: () => void
  onExit: () => void
  onCancel: () => void
}) {
  return (
    <div className="preview-modal" role="dialog" aria-label="关闭确认">
      <div className="preview-modal__inner" style={{ maxWidth: 460, width: '92%' }}>
        <div className="preview-modal__header">
          <div className="preview-modal__title">
            {scanActive ? '扫描进行中，确认要关闭吗？' : '关闭应用？'}
          </div>
        </div>
        <div className="preview-modal__body" style={{ padding: '18px 20px', display: 'block' }}>
          <p className="muted" style={{ margin: 0, lineHeight: 1.6 }}>
            {scanActive ? (
              <>
                当前有扫描任务正在执行。<b>退出应用会丢失扫描进度</b>，下次需要从头重扫
                （或从断点续扫）。
                <br />
                你也可以选择“最小化”，扫描会在后台继续。
              </>
            ) : (
              '你想要退出应用，还是只把窗口最小化到任务栏？'
            )}
          </p>
        </div>
        <div
          className="preview-modal__footer"
          style={{ display: 'flex', gap: 8, justifyContent: 'flex-end', padding: '12px 20px' }}
        >
          <button className="btn btn--ghost" onClick={onCancel}>
            取消
          </button>
          <button className="btn btn--ghost" onClick={onMinimize}>
            最小化
          </button>
          <button className="btn btn--primary" onClick={onExit}>
            {scanActive ? '强制退出' : '退出应用'}
          </button>
        </div>
      </div>
    </div>
  )
}

type BannerProps = {
  locale: Locale
  state: UpdateState
  busy: boolean
  acting: boolean
  onDownload: () => void
  onRestart: () => void
  onCancel: () => void
  onDismiss: () => void
  onOpenRelease: () => void
}

export function UpdateBanner({
  state,
  locale,
  busy,
  acting,
  onDownload,
  onRestart,
  onCancel,
  onDismiss,
  onOpenRelease,
}: BannerProps) {
  const en = locale === 'en'
  const { pending, info, downloading, progress, dismissed } = state
  const required = pending?.required ?? info?.required ?? false
  const rollback = pending?.rollback ?? info?.rollback ?? false
  const version = pending?.version ?? info?.latestVersion
  if (!downloading && !pending && (!info?.hasUpdate || (dismissed && !required))) return null
  if (busy && !downloading && !required) return null

  const label = rollback ? (en ? 'Rollback' : '版本回退') : en ? 'Update' : '软件更新'
  const pct =
    progress && progress.bytesTotal > 0
      ? Math.max(0, Math.min(100, Math.round((progress.bytesDone / progress.bytesTotal) * 100)))
      : null
  const speed = progress?.speed ?? 0
  const variant = downloading ? 'downloading' : pending ? 'ready' : 'available'
  return (
    <div
      role="status"
      className={`update-banner update-banner--${variant}${required ? ' update-banner--required' : ''}`}
    >
      <span>
        {required && <strong>{en ? 'Required · ' : '必须安装 · '}</strong>}
        {label} <b>{version}</b>{' '}
        {downloading ? (
          <>
            {en ? 'Downloading' : '正在下载'} {pct !== null ? `${pct}%` : '…'}
            {speed > 0 && <small className="muted"> · {(speed / 1048576).toFixed(1)} MiB/s</small>}
          </>
        ) : pending ? (
          en ? (
            'Verified and ready to install'
          ) : (
            '已验证，可安装'
          )
        ) : en ? (
          'Available'
        ) : (
          '可用'
        )}
        {busy && !downloading && (
          <small> · {en ? 'Waiting for tasks to finish' : '等待当前任务结束'}</small>
        )}
      </span>
      {downloading ? (
        <button className="btn btn--sm btn--ghost" disabled={acting} onClick={onCancel}>
          {en ? 'Cancel download' : '取消下载'}
        </button>
      ) : pending ? (
        <>
          <button
            className="btn btn--sm btn--primary"
            disabled={busy || acting}
            onClick={onRestart}
          >
            {rollback
              ? en
                ? 'Restart and roll back'
                : '重启并回退'
              : en
                ? 'Restart and install'
                : '重启并安装'}
          </button>
          {!required && (
            <button className="btn btn--sm btn--ghost" disabled={acting} onClick={onCancel}>
              {en ? 'Discard' : '放弃更新'}
            </button>
          )}
        </>
      ) : (
        <>
          <button
            className="btn btn--sm btn--primary"
            disabled={busy || acting}
            onClick={onDownload}
          >
            {en ? 'Download' : '下载'}
          </button>
          {releasePage(info?.downloadPage) && (
            <button className="btn btn--sm" onClick={onOpenRelease}>
              {en ? 'Release notes' : '查看发布说明'}
            </button>
          )}
          {!required && (
            <button className="btn btn--sm btn--ghost" onClick={onDismiss}>
              {en ? 'Later' : '稍后'}
            </button>
          )}
        </>
      )}
    </div>
  )
}
