import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import type { Locale } from '../catalog'
import type { StagedUpdate, UpdateCheckResult, UpdateProgress, WailsApp } from '../types/wails'
import {
  initialUpdate,
  pickAssetForPlatform,
  releasePage,
  trackIdle,
  updateState,
  updateErrorMessage,
} from '../updates'
import { toast } from '../toast'

export function useDesktopUpdates(
  app: WailsApp | null,
  runtime: Window['runtime'],
  locale: Locale,
  platform: string,
  busy: boolean,
) {
  const [state, dispatch] = useReducer(updateState, initialUpdate)
  const [acting, setActing] = useState(false)
  const en = locale === 'en'
  const showError = useCallback(
    (title: string, reason: unknown) => {
      toast.error({
        title,
        description: updateErrorMessage(reason, en),
        dedupeKey: 'application-update-error',
      })
    },
    [en],
  )
  const confirmed = useRef<WailsApp | null>(null)
  const canInstall = useRef(false)
  const canceling = useRef(false)
  canInstall.current = !!state.pending && !state.downloading && !busy && !acting

  // Keep startup acknowledgement independent of drive enumeration, VSS,
  // settings reads and any other work that may depend on external devices.
  useEffect(() => {
    if (!app?.ConfirmUpdateHealth || confirmed.current === app) return
    confirmed.current = app
    app
      .ConfirmUpdateHealth()
      .catch((e) => showError(en ? 'Startup confirmation failed' : '启动确认失败', e))
  }, [app, en, showError])

  useEffect(() => {
    if (!app || !runtime?.EventsOn) return
    let current = true
    const onOffer = (info: UpdateCheckResult) => {
      current = false
      dispatch({ type: 'offer', info })
    }
    const onProgress = (progress: UpdateProgress) => {
      current = false
      dispatch({ type: 'progress', progress })
    }
    const onStaged = (pending: StagedUpdate | null) => {
      current = false
      dispatch({ type: 'staged', pending })
    }
    const onFailure = (err: unknown) => {
      current = false
      dispatch({ type: 'failure' })
      showError(en ? 'Update download failed' : '下载更新失败', err)
    }
    const clear = () => {
      current = false
      dispatch({ type: canceling.current ? 'cancel' : 'clear' })
      canceling.current = false
    }
    const remove = [
      runtime.EventsOn('update:available', onOffer),
      runtime.EventsOn('update:downloaded', onStaged),
      runtime.EventsOn('update:downloadProgress', onProgress),
      runtime.EventsOn('update:downloadError', onFailure),
      runtime.EventsOn('update:cleared', clear),
    ]
    app
      .GetPendingUpdate?.()
      .then((p) => {
        if (current && p) onStaged(p)
      })
      .catch((e) => {
        if (current) showError(en ? 'Cannot verify staged update' : '无法核对待安装更新', e)
      })
    return () => {
      current = false
      remove.forEach((off) => off?.())
    }
  }, [app, runtime, en, showError])

  useEffect(() => {
    if (!app?.ApplyIdleUpdate) return
    return trackIdle(
      window,
      () => canInstall.current,
      () => app.ApplyIdleUpdate(),
      (e) => showError(en ? 'Idle update failed' : '空闲安装失败', e),
    )
  }, [app, en, showError])

  const onChecked = useCallback(
    (info: UpdateCheckResult) => dispatch({ type: 'offer', info, manual: true }),
    [],
  )
  const onDownload = async () => {
    if (!app || !state.info || state.downloading) return
    const asset = pickAssetForPlatform(state.info.assets, platform)
    if (!asset) {
      toast.warning(
        en
          ? 'No verified desktop package for this platform.'
          : '当前平台没有唯一的已验证桌面安装包。',
      )
      return
    }
    dispatch({ type: 'progress' })
    try {
      await app.DownloadUpdate(state.info.latestVersion, asset.downloadUrl, asset.name, asset.size)
    } catch (e) {
      dispatch({ type: 'failure' })
      showError(en ? 'Could not start download' : '无法启动下载', e)
    }
  }
  const onRestart = async () => {
    if (!app || !state.pending || busy || acting) return
    const version = state.pending.version
    if (
      !window.confirm(
        en ? `Close the app and install ${version} now?` : `是否关闭应用并安装 ${version}？`,
      )
    )
      return
    setActing(true)
    try {
      await app.ApplyPendingUpdate()
    } catch (e) {
      showError(en ? 'Installation failed' : '安装失败', e)
      setActing(false)
    }
  }
  const onCancel = async () => {
    if (!app || acting) return
    setActing(true)
    try {
      canceling.current = true
      await app.CancelPendingUpdate()
      if (canceling.current) dispatch({ type: 'cancel' })
    } catch (e) {
      canceling.current = false
      showError(en ? 'Unable to cancel update' : '取消更新失败', e)
    } finally {
      setActing(false)
    }
  }
  const onOpenRelease = async () => {
    const url = releasePage(state.info?.downloadPage)
    if (!url || !runtime?.BrowserOpenURL) {
      toast.warning(en ? 'Release page unavailable' : '发布页不可用')
      return
    }
    try {
      await runtime.BrowserOpenURL(url)
    } catch (e) {
      showError(en ? 'Unable to open release notes' : '无法打开发行说明', e)
    }
  }

  return {
    onChecked,
    banner: {
      state,
      locale,
      busy,
      acting,
      onDownload,
      onRestart,
      onCancel,
      onOpenRelease,
      onDismiss: () => dispatch({ type: 'dismiss' }),
    },
  }
}
