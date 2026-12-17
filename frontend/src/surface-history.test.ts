import { afterEach, describe, expect, it, vi } from 'vitest'
import { batchIssue, type Choice } from './pages/SurfaceSources'
import {
  chooseDestination,
  defaultOutput,
  importPins,
  recentFolders,
  rememberFolder,
  rememberTask,
  resultFile,
} from './surface-history'
import { newSurfaceRequest } from './surface'

describe('扫盘报告目录', () => {
  afterEach(() => vi.unstubAllGlobals())
  it('优先桌面，跟随重定向，近期目录去重且不覆盖默认选择', () => {
    const db = new Map<string, string>()
    vi.stubGlobal('localStorage', {
      getItem: (key: string) => db.get(key),
      setItem: (key: string, value: string) => db.set(key, value),
    })
    const dirs = { desktop: '/desk', documents: '/docs', install: '/app' }
    expect(defaultOutput(dirs)).toBe('/desk')
    expect(defaultOutput({ documents: '/docs' })).toBe('/docs')
    chooseDestination('/docs', dirs)
    expect(defaultOutput({ ...dirs, documents: '/moved' })).toBe('/moved')
    chooseDestination('/custom', dirs)
    rememberFolder('/old')
    rememberFolder('/old')
    expect(recentFolders()).toEqual(['/old', '/custom', '/docs'])
    expect(defaultOutput(dirs)).toBe('/custom')
    const pin = 'f'.repeat(64)
    rememberTask({
      id: 'import',
      state: 'completed',
      directory: '/old/import',
      request: { ...newSurfaceRequest(), output: '/old' },
      importTotal: 1,
      indexSHA256: pin,
    })
    expect(importPins()).toEqual([['/old/import', pin]])
    expect(defaultOutput(dirs)).toBe('/custom')
  })
  it('历史记录不依赖可写的浏览器存储，兼容 Windows 和 Unix 路径', () => {
    vi.stubGlobal('localStorage', {
      getItem() {
        throw Error('blocked')
      },
      setItem() {
        throw Error('blocked')
      },
    })
    chooseDestination('/old', {})
    expect(defaultOutput({ desktop: '/desk' })).toBe('/desk')
    expect(recentFolders()).toEqual([])
    expect(resultFile('C:\\records\\001')).toBe('C:\\records\\001\\result.json')
    expect(resultFile('/records/001')).toBe('/records/001/result.json')
  })
})

describe('多盘核对', () => {
  const disks = [{ path: 'disk-a' }, { path: 'disk-b' }]
  const health = { healthy: true, available: true, serial: 'SN-111' }
  const a = { source: 'disk-a', health }
  const b = { source: 'disk-b', health: { ...health, serial: 'SN-222' } }
  const issue = (item: Choice, require = false) =>
    batchIssue(item, [item, b], disks, require, false)
  it('确认每块盘的序列号，镜像无需 SMART', () => {
    expect(issue(a)).toBe('')
    expect(issue({ source: 'copy.img', image: true }, true)).toBe('')
    expect(issue({ source: 'disk-a' })).toContain('正在读取')
    expect(issue({ source: 'disk-c', health })).toContain('断开')
    expect(issue({ ...a, health: b.health })).toContain('重复')
    expect(issue({ ...a, health: { ...health, serial: '' } })).toContain('无法取得')
  })
  it('身份冲突、高风险和缺失的必需 SMART 均阻止启动', () => {
    expect(issue({ ...a, health: { ...health, source: 'identity-conflict' } })).toContain('冲突')
    expect(issue({ ...a, health: { ...health, temperature: 60 } })).toContain('高风险')
    const blocked = { ...a, health: { ...health, available: false } }
    expect(issue(blocked)).toBe('')
    expect(issue(blocked, true)).toContain('SMART')
  })
})
