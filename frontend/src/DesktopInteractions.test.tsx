// @vitest-environment jsdom
import { act } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { WailsApp } from './types/wails'
import { SurfacePage } from './pages/SurfacePage'
import { TopBar } from './components/shell/TopBar'
import { AboutModal } from './components/modals/AboutModal'

const drives = [0, 1, 2].map((n) => ({
  path: String.raw`\\.\PhysicalDrive${n}`,
  driveType: 'physical',
  name: 'Disk ' + n,
}))
const output = { desktop: 'C:\\Desktop', documents: 'D:\\Documents', install: 'C:\\App' }
let root: Root
let container: HTMLDivElement

beforeEach(() => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true)
  localStorage.clear()
  container = document.createElement('div')
  document.body.append(container)
  root = createRoot(container)
})
afterEach(async () => {
  await act(async () => root.unmount())
  container.remove()
  vi.unstubAllGlobals()
})

function control(selector: string, text: string) {
  const node = Array.from(container.querySelectorAll<HTMLElement>(selector)).find(
    (el) => el.textContent?.trim() === text,
  )
  if (!node) throw Error('找不到控件 ' + text)
  return node
}
const button = (text: string) => control('button', text) as HTMLButtonElement
const click = (node: HTMLElement) => act(async () => node.click())
function change(input: HTMLInputElement, value: string) {
  return act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value)
    input.dispatchEvent(new Event('input', { bubbles: true }))
  })
}

async function render(windows = false) {
  const start = vi.fn(async () => false)
  const preview = vi.fn(async () => ({ approval: 'approved', plan: { title: 'HD Tune' } }))
  const list = vi.fn(async () => [
    {
      source: 'Test disk',
      directory: 'D:\\reports',
      serial: 'SN-111',
      grade: 'A',
      status: 'complete',
      screenshots: true,
      resultPath: 'D:\\reports\\result.json',
      modified: 1,
    },
  ])
  const app = {
    Platform: async () => (windows ? 'windows' : 'linux'),
    SurfaceReportLocations: async () => output,
    QueryDiskHealth: async (path: string) => ({
      available: true,
      healthy: true,
      serial: path === drives[1].path ? 'SN-222' : 'SN-111',
    }),
    IsSystemDrive: async () => false,
    PreviewSurfaceCapture: preview,
    ListSurfaceHistory: list,
    SelectImageFile: async () => '/disk.img',
  } as unknown as WailsApp
  await act(async () =>
    root.render(
      <SurfacePage
        app={app}
        locale="zh"
        drives={drives}
        refresh={async () => {}}
        busy={false}
        surface={{ task: null, active: false, start, stop: async () => {}, error: '' }}
      />,
    ),
  )
  container.querySelector<HTMLElement>('.sf-body')!.scrollTo = vi.fn()
  return { start, preview, list }
}

describe('扫盘交互', () => {
  it('拦截重复设备，只提交用户核对过的两块盘和报告位置', async () => {
    const { start } = await render()
    await click(button('个人文档'))
    await click(control('label', '批量检测'))
    const boxes = container.querySelectorAll<HTMLInputElement>('.sf-sources input')
    await click(boxes[0])
    expect(button('开始批量扫盘').disabled).toBe(true)
    await click(boxes[1])
    await click(boxes[2])
    expect(container.textContent).toContain('序列号重复')
    expect(button('开始批量扫盘').disabled).toBe(true)
    await click(boxes[2])
    await click(button('开始批量扫盘'))
    expect(start).toHaveBeenCalledTimes(1)
    expect(start).toHaveBeenCalledWith(
      expect.objectContaining({
        source: '',
        output: output.documents,
        attachScreenshots: false,
        targets: [
          { source: drives[0].path, serial: 'SN-111' },
          { source: drives[1].path, serial: 'SN-222' },
        ],
      }),
    )
  })

  it('按序列号过滤和清空历史记录，不启动扫描', async () => {
    const { list, start } = await render()
    await click(button('查看历史报告'))
    expect(list).toHaveBeenCalledWith(output.desktop)
    const search = container.querySelector<HTMLInputElement>('input[aria-label="搜索历史报告"]')!
    await change(search, 'missing')
    expect(container.textContent).not.toContain('SN-111')
    await click(container.querySelector<HTMLElement>('[aria-label="清空搜索"]')!)
    expect(container.textContent).toContain('SN-111')
    expect(container.textContent).toContain('含截图')
    expect(start).not.toHaveBeenCalled()
  })

  it('截图预览使用公共位置和 PDF 设置，更改位置后必须重新预览', async () => {
    const { start, preview } = await render(true)
    const panel = container.querySelector('details')!
    panel.open = true
    await change(panel.querySelector<HTMLInputElement>('input[type=number]')!, '42')
    await click(button('个人文档'))
    await click(control('label', '同时生成 PDF'))
    await click(button('预览采集计划'))
    expect(preview).toHaveBeenCalledWith('HDTune', 42, 3, 30, output.documents, '', 0, false, true)
    expect(container.textContent).toContain('确认窗口并开始采集')
    await click(button('桌面'))
    expect(container.textContent).not.toContain('确认窗口并开始采集')
    expect(start).not.toHaveBeenCalled()
    await click(button('预览采集计划'))
    await click(button('确认窗口并开始采集'))
    expect(start).toHaveBeenCalledWith({ captureApproval: 'approved' })
  })
})

describe('系统工具', () => {
  it('仅提供暗黑、明亮和跟随系统，支持方向键切换', async () => {
    const changeTheme = vi.fn()
    await act(async () =>
      root.render(
        <TopBar
          locale="zh"
          theme="light"
          resolvedTheme="light"
          statusTitle=""
          inWorkbenchOrRecovery={false}
          onThemeChange={changeTheme}
          onOpenCommandPalette={() => {}}
          onGoHome={() => {}}
        />,
      ),
    )
    const buttons = container.querySelectorAll<HTMLElement>('[role="radio"]')
    expect(Array.from(buttons, (node) => node.textContent)).toEqual(['暗黑', '明亮', '跟随系统'])
    expect(buttons[1].getAttribute('aria-checked')).toBe('true')
    buttons[1].focus()
    await act(async () => {
      buttons[1].dispatchEvent(new KeyboardEvent('keydown', { key: 'ArrowRight', bubbles: true }))
    })
    expect(changeTheme).toHaveBeenCalledWith('system')
  })

  it('读取更新记录后仍隐藏升级设置，检查更新与关闭按钮可用', async () => {
    const onClose = vi.fn()
    const app = {
      GetUpdateStatus: async () => ({
        deviceId: 'PRIVATE-ID',
        settings: { channel: 'canary', mode: 'silent', intervalMinutes: 360 },
        rollbackAvailable: true,
      }),
      CheckForUpdate: vi.fn(async () => ({ hasUpdate: false })),
    } as unknown as WailsApp
    await act(async () =>
      root.render(
        <AboutModal
          locale="zh"
          open
          wailsApp={app}
          appVersion="test"
          platform="windows"
          isAdmin={false}
          resolvedTheme="dark"
          onClose={onClose}
        />,
      ),
    )
    expect(container.textContent).toContain('回退上一版本')
    expect(container.textContent).not.toMatch(
      /自动更新设置|更新通道|安装 ID|PRIVATE-ID|canary|silent/,
    )
    expect(container.querySelector('input, select')).toBeNull()
    await click(button('检查更新'))
    expect(app.CheckForUpdate).toHaveBeenCalledTimes(1)
    await click(container.querySelector<HTMLElement>('button[aria-label="关闭"]')!)
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})

it('uses Minerva for the assistant, including the prompt, model and source picker', async () => {
  const { WishDesk } = await import('./pages/WishDesk')
  const close = vi.fn()
  const app = {
    PlanWish: vi.fn(async () => ({ kind: 'recover', digest: 'test', steps: [], notices: [] })),
  } as unknown as WailsApp
  await act(async () =>
    root.render(
      <WishDesk
        app={app}
        drives={drives}
        busy={false}
        en={false}
        close={close}
        surface={() => {}}
      />,
    ),
  )
  const dialog = document.querySelector<HTMLElement>('[data-minerva="modal"][data-part="content"]')!
  expect(dialog).toBeTruthy()
  const prompt = dialog.querySelector<HTMLTextAreaElement>('textarea[data-minerva="textarea"]')!
  await click(dialog.querySelector('[role="checkbox"],input[type=checkbox]')!)
  expect(dialog.querySelector('[data-minerva="input"]')).toBeTruthy()
  await click(dialog.querySelector('[role="checkbox"],input[type=checkbox]')!)
  const pick = (text: string) =>
    Array.from(dialog.querySelectorAll('button')).find((el) => el.textContent?.trim() === text)!
  await click(pick('找回年报'))
  expect(prompt.value).toContain('年报')
  const request = prompt.value
  await click(pick('生成计划'))
  expect(app.PlanWish).toHaveBeenCalledWith(request, '')
  expect(dialog.querySelector('[data-minerva="select"][role="combobox"]')).toBeTruthy()
  await click(dialog.querySelector('[aria-label="关闭"]')!)
  expect(close).toHaveBeenCalledOnce()
})

it('keeps native Mac controls clear and uses the correct search shortcut', async () => {
  for (const platform of ['darwin', 'windows', 'linux']) {
    await act(async () =>
      root.render(
        <TopBar
          platform={platform}
          locale="zh"
          theme="dark"
          resolvedTheme="dark"
          statusTitle="ready"
          inWorkbenchOrRecovery={false}
          onThemeChange={() => {}}
          onOpenCommandPalette={() => {}}
          onGoHome={() => {}}
        />,
      ),
    )
    expect(container.querySelector('header')?.dataset.platform).toBe(platform)
    expect(container.querySelector('kbd')?.textContent).toBe(
      platform === 'darwin' ? '⌘K' : 'Ctrl K',
    )
  }
})

it('shows installation instructions instead of reading unusable update history', async () => {
  const app = { GetUpdateStatus: vi.fn() } as unknown as WailsApp
  await act(async () =>
    root.render(
      <AboutModal
        open
        locale="zh"
        wailsApp={app}
        appVersion="test"
        platform="darwin"
        isAdmin={true}
        resolvedTheme="dark"
        updatePause="mac-location"
        onClose={() => {}}
      />,
    ),
  )
  expect(container.textContent).toContain('应用程序')
  expect(app.GetUpdateStatus).not.toHaveBeenCalled()
  expect(button('检查更新').disabled).toBe(true)
})

it('separates macOS file access from running a privileged process', async () => {
  const { DiskAccessNotice } = await import('./components/DiskAccessNotice')
  const request = vi.fn(),
    settings = vi.fn()
  await act(async () =>
    root.render(
      <DiskAccessNotice
        platform="darwin"
        locale="zh"
        onRequestElevation={request}
        onOpenPermissionSettings={settings}
      />,
    ),
  )
  expect(container.textContent).toContain('文件模式')
  expect(container.textContent).not.toContain('未授权')
  expect(container.querySelector('[data-minerva=alert]')).toBeTruthy()
  await click(button('完全磁盘访问设置'))
  expect(settings).toHaveBeenCalledOnce()
  expect(request).not.toHaveBeenCalled()
  await click(button('以管理员身份重启'))
  expect(request).toHaveBeenCalledOnce()
})
