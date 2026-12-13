import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { StagedUpdate, UpdateCheckResult, UpdatePreferences } from '../types/wails'
import { initialUpdate, releasePage, trackIdle, updateState, type UpdateState } from '../updates'
import { pickAssetForPlatform, UpdateBanner } from './AppChrome'
import { rollbackConfirmation, validPreferences } from './modals/UpdateManagement'
import { AboutModal } from './modals/AboutModal'

const asset = (name: string) => ({ name, size: 100, downloadUrl: 'https://example.org/' + name })
const release = 'https://github.com/example/app/releases/tag/v3.0.0-beta.1'
const info: UpdateCheckResult = {
  hasUpdate: true,
  channel: 'beta',
  required: false,
  rollback: false,
  sequence: 1,
  rollout: 100,
  latestVersion: 'v3.0.0-beta.1',
  currentVersion: 'v2.0.0',
  downloadPage: release,
  assets: [asset('DataRecovery-windows-arm64.exe')],
}
const staged: StagedUpdate = {
  version: info.latestVersion,
  channel: info.channel,
  required: false,
  rollback: false,
}
const offer = updateState(initialUpdate, { type: 'offer', info })

function banner(state: UpdateState, busy = false, locale: 'en' | 'zh' = 'en') {
  const action = () => {}
  return renderToStaticMarkup(
    createElement(UpdateBanner, {
      state,
      locale,
      busy,
      acting: false,
      onDownload: action,
      onRestart: action,
      onCancel: action,
      onDismiss: action,
      onOpenRelease: action,
    }),
  )
}

describe('single desktop release selected by the backend', () => {
  it.each([
    ['windows', 'DataRecovery-windows-arm64.exe'],
    ['darwin', 'DataRecovery-v2.8.54-darwin-arm64.zip'],
    ['linux', 'DataRecovery-v2.8.54-linux-amd64.tar.gz'],
    ['linux', 'DataRecovery-linux-amd64'],
  ])('allows the selected %s build %s', (platform, name) => {
    const selected = asset(name)
    expect(pickAssetForPlatform([selected], platform)).toBe(selected)
  })

  it('never falls back to the first file or an unsupported platform', () => {
    const selected = info.assets[0]
    expect(pickAssetForPlatform([selected, selected], 'windows')).toBeNull()
    expect(pickAssetForPlatform([selected], 'freebsd')).toBeNull()
    expect(pickAssetForPlatform([selected], 'linux')).toBeNull()
    expect(pickAssetForPlatform([], 'windows')).toBeNull()
    expect(pickAssetForPlatform(undefined, 'windows')).toBeNull()
    expect(pickAssetForPlatform([{ ...selected, size: 0 }], 'windows')).toBeNull()
    expect(pickAssetForPlatform([{ ...selected, size: 2 ** 30 + 1 }], 'windows')).toBeNull()
    expect(
      pickAssetForPlatform([{ ...selected, downloadUrl: 'file:///tmp/app.exe' }], 'windows'),
    ).toBeNull()
    expect(pickAssetForPlatform([{ ...selected, downloadUrl: '' }], 'windows')).toBeNull()
  })

  it.each([
    ['windows', 'data-recovery-cli-windows-amd64.exe'],
    ['windows', '../DataRecovery.exe'],
    ['linux', 'DataRecovery-linux-amd64.deb'],
    ['linux', 'DataRecovery-linux-amd64.gz'],
    ['darwin', 'DataRecovery-darwin-arm64.dmg'],
    ['darwin', 'DataRecovery-linux-amd64.zip'],
  ])('blocks %s package %s', (platform, name) => {
    expect(pickAssetForPlatform([asset(name)], platform)).toBeNull()
  })

  it('only opens release pages over authenticated GitHub HTTPS paths', () => {
    expect(releasePage(release)).toBe(release)
    for (const bad of [
      'javascript:alert(1)',
      release.replace('https:', 'http:'),
      release.replace('github.com', 'github.com.example.org'),
      release.replace('github.com', 'user@github.com'),
      release.replace('/releases/tag/', '/issues/'),
      release + '?goto=evil',
      'invalid',
    ])
      expect(releasePage(bad)).toBeNull()
    expect(banner({ ...offer, info: { ...info, downloadPage: 'file:///local' } })).not.toContain(
      'Release notes',
    )
  })
})

describe('desktop update events', () => {
  it('clears stale prompts and resets a later choice on a new or manual offer', () => {
    expect(banner(offer)).toContain('Later')
    expect(banner(offer, true)).toBe('')
    const dismissed = updateState(offer, { type: 'dismiss' })
    expect(banner(updateState(dismissed, { type: 'offer', info }))).toBe('')
    expect(banner(updateState(dismissed, { type: 'offer', info, manual: true }))).toContain(
      'Download',
    )
    expect(
      banner(updateState(dismissed, { type: 'offer', info: { ...info, latestVersion: 'v4.0.0' } })),
    ).toContain('v4.0.0')
    const ready = updateState(offer, { type: 'staged', pending: staged })
    expect(banner(ready)).toContain('Discard')
    expect(updateState(ready, { type: 'offer', info: { ...info, hasUpdate: false } })).toBe(
      initialUpdate,
    )
    expect(updateState(ready, { type: 'staged', pending: null })).toBe(initialUpdate)
    expect(updateState(ready, { type: 'clear' })).toBe(initialUpdate)
    expect(
      updateState(ready, { type: 'offer', info: { ...info, channel: 'stable' } }).pending,
    ).toBeNull()
  })

  it('keeps required rollback visible while blocking restart during a task', () => {
    const required = { ...info, required: true, rollback: true }
    const urgent = updateState(updateState(offer, { type: 'dismiss' }), {
      type: 'offer',
      info: required,
    })
    expect(updateState(urgent, { type: 'dismiss' })).toBe(urgent)
    expect(banner(urgent)).not.toContain('Later')
    const stopped = updateState(updateState(urgent, { type: 'progress' }), { type: 'cancel' })
    expect(banner(stopped)).toContain('Download')
    expect(banner(updateState(stopped, { type: 'cancel' }))).toContain('Required')
    expect(updateState(stopped, { type: 'clear' })).toBe(initialUpdate)
    expect(updateState(offer, { type: 'cancel' })).toBe(initialUpdate)
    expect(banner(urgent, true, 'zh')).toContain('必须安装')
    const ready = updateState(updateState(initialUpdate, { type: 'staged', pending: staged }), {
      type: 'offer',
      info: required,
    })
    const output = banner(ready, true)
    expect(output).toContain('Required')
    expect(output).toContain('Restart and roll back')
    expect(output).toContain('disabled')
    expect(output).not.toContain('Discard')
    expect(banner(ready, false, 'zh')).toContain('版本回退')
  })

  it('allows cancellation during download and retry after failure', () => {
    const progress = { bytesDone: 123, bytesTotal: 100, speed: 1048576, etaSec: 0 }
    const active = updateState(offer, { type: 'progress', progress })
    expect(banner(active, true)).toContain('Cancel download')
    expect(banner(active)).toContain('100%')
    expect(banner(active)).toContain('1.0 MiB/s')
    const failed = updateState(active, { type: 'failure' })
    expect(failed.progress).toBeNull()
    expect(banner(failed)).toContain('Download')
    const ready = updateState(active, { type: 'staged', pending: staged })
    expect(ready.downloading).toBe(false)
    expect(banner(ready)).toContain('Restart and install')
  })
})

describe('update management', () => {
  it('distinguishes local rollback from a signed network retrieval before confirming', () => {
    expect(rollbackConfirmation(true)).toContain('this device')
    expect(rollbackConfirmation(false)).toContain('本机')
    expect(rollbackConfirmation(false, 'v2.1.0')).toContain('下载 v2.1.0，验签后安装并重启')
    expect(rollbackConfirmation(true, 'v2.1.0')).toContain(
      'Download v2.1.0 from the signed release repository',
    )
  })
  it('validates policy limits locally', () => {
    const prefs: UpdatePreferences = {
      channel: 'stable',
      mode: 'silent',
      intervalMinutes: 15,
      telemetry: false,
    }
    expect(validPreferences(prefs)).toBe(true)
    expect(validPreferences({ ...prefs, mode: 'idle', intervalMinutes: 10080 })).toBe(true)
    for (const intervalMinutes of [14, 10081, 15.1, NaN])
      expect(validPreferences({ ...prefs, intervalMinutes })).toBe(false)
    expect(validPreferences({ ...prefs, mode: 'unknown' })).toBe(false)
    expect(validPreferences({ ...prefs, channel: 'unknown' })).toBe(false)
  })
  it.each(['en', 'zh'] as const)('reports update traffic in %s', (locale) => {
    const output = renderToStaticMarkup(
      createElement(AboutModal, {
        open: true,
        locale,
        platform: 'darwin',
        appVersion: 'v2.0.0',
        isAdmin: false,
        resolvedTheme: 'dark',
        wailsApp: null,
        onClose: () => {},
      }),
    )
    expect(output).toContain(locale === 'en' ? 'use the network' : '会访问网络')
    expect(output).not.toContain('零外网')
  })
})

describe('idle installation', () => {
  afterEach(() => {
    vi.useRealTimers()
  })
  const minute = 60_000
  it('requires a staged update, no tasks and 15 minutes of uninterrupted inactivity', async () => {
    vi.useFakeTimers()
    const target = new EventTarget()
    const apply = vi.fn(async () => {})
    let eligible = false
    const stop = trackIdle(target, () => eligible, apply, vi.fn())
    await vi.advanceTimersByTimeAsync(18 * minute)
    expect(apply).not.toHaveBeenCalled()
    eligible = true
    for (const event of ['keydown', 'pointermove', 'wheel', 'input', 'touchstart']) {
      target.dispatchEvent(new Event(event))
      await vi.advanceTimersByTimeAsync(14 * minute)
      expect(apply).not.toHaveBeenCalled()
    }
    await vi.advanceTimersByTimeAsync(minute)
    expect(apply).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(minute)
    expect(apply).toHaveBeenCalledTimes(2)
    stop()
    await vi.advanceTimersByTimeAsync(minute)
    expect(apply).toHaveBeenCalledTimes(2)
  })
  it('waits for the previous request, reports failures and retries', async () => {
    vi.useFakeTimers()
    let finish!: () => void
    const wait = new Promise<void>((resolve) => {
      finish = resolve
    })
    const apply = vi.fn(async () => {
      await wait
      throw new Error('busy')
    })
    const failed = vi.fn()
    const stop = trackIdle(new EventTarget(), () => true, apply, failed)
    await vi.advanceTimersByTimeAsync(18 * minute)
    expect(apply).toHaveBeenCalledTimes(1)
    finish()
    await vi.advanceTimersByTimeAsync(0)
    expect(failed).toHaveBeenCalledTimes(1)
    await vi.advanceTimersByTimeAsync(minute)
    expect(apply).toHaveBeenCalledTimes(2)
    stop()
  })
})
