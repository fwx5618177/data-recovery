import type { StagedUpdate, UpdateAsset, UpdateCheckResult, UpdateProgress } from './types/wails'

export type UpdateState = {
  info: UpdateCheckResult | null
  pending: StagedUpdate | null
  progress: UpdateProgress | null
  downloading: boolean
  dismissed: boolean
}

export const initialUpdate: UpdateState = {
  info: null,
  pending: null,
  progress: null,
  downloading: false,
  dismissed: false,
}

export type UpdateEvent =
  | { type: 'offer'; info: UpdateCheckResult; manual?: boolean }
  | { type: 'progress'; progress?: UpdateProgress }
  | { type: 'staged'; pending: StagedUpdate | null }
  | { type: 'dismiss' | 'failure' | 'clear' | 'cancel' }

export function updateState(state: UpdateState, event: UpdateEvent): UpdateState {
  switch (event.type) {
    case 'offer': {
      const info = event.info
      if (!info.hasUpdate) return initialUpdate
      const same =
        state.info?.latestVersion === info.latestVersion && state.info.channel === info.channel
      const selected = state.pending
      const pending =
        selected?.version === info.latestVersion && selected.channel === info.channel
          ? { ...selected, required: info.required, rollback: info.rollback }
          : null
      return {
        ...(same ? state : initialUpdate),
        info,
        pending,
        dismissed: same && !event.manual && !info.required && state.dismissed,
      }
    }
    case 'progress':
      return { ...state, progress: event.progress ?? null, downloading: true, dismissed: false }
    case 'staged':
      return event.pending?.version
        ? { ...state, pending: event.pending, progress: null, downloading: false, dismissed: false }
        : initialUpdate
    case 'cancel':
      // Stopping an in-flight download cannot dismiss a mandatory release.
      // The Wails clear event and the RPC completion may arrive in either order.
      return state.info?.required ? { ...initialUpdate, info: state.info } : initialUpdate
    case 'failure':
      return { ...state, progress: null, downloading: false, dismissed: false }
    case 'dismiss':
      return state.info?.required || state.pending || state.downloading
        ? state
        : { ...state, dismissed: true }
    case 'clear':
      return initialUpdate
  }
}

function httpsLink(raw: string) {
  if (
    typeof raw !== 'string' ||
    !raw.startsWith('https://') ||
    raw.includes('\\') ||
    raw.length >= 4096
  )
    return null
  try {
    const url = new URL(raw)
    if (url.protocol === 'https:' && !url.username && !url.password && !url.hash && !url.search)
      return url
  } catch {
    /* A malformed URL must never reach a native launcher. */
  }
  return null
}

export function releasePage(raw?: string) {
  const url = raw ? httpsLink(raw) : null
  return url &&
    url.host === 'github.com' &&
    /^\/[\w.-]+\/[\w.-]+\/releases\/tag\/v[\w.-]+$/.test(url.pathname)
    ? url.href
    : null
}

// The signed feed selects the only permitted package in Go. Never guess a CPU
// architecture or use the first entry of a mixed list in the renderer.
export function pickAssetForPlatform(assets: UpdateAsset[] | undefined, platform: string) {
  if (
    !Array.isArray(assets) ||
    assets.length !== 1 ||
    !['windows', 'linux', 'darwin'].includes(platform)
  )
    return null
  const asset = assets[0]
  if (
    !asset ||
    typeof asset.name !== 'string' ||
    !/^[a-zA-Z0-9][\w.-]{0,180}$/.test(asset.name) ||
    !Number.isSafeInteger(asset.size) ||
    asset.size <= 0 ||
    asset.size > 2 ** 30 ||
    !httpsLink(asset.downloadUrl)
  )
    return null
  const name = asset.name.toLowerCase()
  const os = /(?:^|[._-])(windows|linux|darwin)(?:[._-]|$)/.exec(name)?.[1]
  if (
    (os && os !== platform) ||
    /(?:^|[-_.])cli(?:[-_.]|$)/.test(name) ||
    /\.(?:deb|rpm|dmg)$/.test(name)
  )
    return null
  if (platform === 'windows') return name.endsWith('.exe') ? asset : null
  if (platform === 'darwin') return name.endsWith('.zip') ? asset : null
  if (name.endsWith('.tar.gz')) return asset
  return /\.(?:exe|zip|gz)$/.test(name) ? null : asset
}

// Use an injectable EventTarget and clock-independent timer for deterministic
// tests. The backend rechecks the selected mode and every running job.
export function trackIdle(
  target: EventTarget,
  ready: () => boolean,
  apply: () => Promise<void>,
  onError: (e: unknown) => void,
) {
  let last = Date.now()
  let running = false
  let closed = false
  const activity = () => {
    last = Date.now()
  }
  const events = ['pointerdown', 'pointermove', 'keydown', 'input', 'wheel', 'touchstart', 'focus']
  events.forEach((event) =>
    target.addEventListener(event, activity, { capture: true, passive: true }),
  )
  const timer = setInterval(async () => {
    if (closed || running || !ready() || Date.now() - last < 15 * 60_000) return
    running = true
    try {
      await apply()
    } catch (e) {
      if (!closed) onError(e)
    } finally {
      running = false
    }
  }, 60_000)
  return () => {
    closed = true
    clearInterval(timer)
    events.forEach((event) => target.removeEventListener(event, activity, { capture: true }))
  }
}

export function updatePauseMessage(reason: string, en: boolean) {
  if (reason === 'mac-location')
    return en
      ? 'Updates paused. Quit the app, drag it to Applications in Finder, then open it there.'
      : '更新已暂停。请退出应用，在访达中将它拖到“应用程序”，再从那里打开。'
  if (reason === 'elevated')
    return en
      ? 'Updates pause during administrator sessions. Quit and reopen normally to resume.'
      : '管理员模式下暂停更新。退出后以普通方式重新打开，即可恢复更新。'
  return ''
}

export function updateErrorMessage(reason: unknown, en: boolean) {
  const message = reason instanceof Error ? reason.message : String(reason ?? '')
  if (message.includes('[UPDATE_UNSAFE_PATH]'))
    return en
      ? 'The update folder failed ownership, permission or link checks. Install manually from the releases page.'
      : '更新目录的链接、所有者或权限未通过校验。请从发布页手动安装。'
  return message
}
