import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import { searchTools } from '../catalog'
import {
  confirmedTargets,
  mapRange,
  newSurfaceRequest,
  surfacePercent,
  surfaceSpeed,
  type SurfaceResult,
  type SurfaceTask,
} from '../surface'
import type { WailsApp } from '../types/wails'
import { SurfacePage } from './SurfacePage'
import { SurfaceDashboard } from './SurfaceDashboard'
import { SurfaceBatchReview } from './SurfaceBatchReview'

const fixture: SurfaceResult = {
  id: 'unit',
  source: 'fixture.img',
  isDevice: false,
  status: 'partial',
  options: { mode: 'quick', passes: 1, blockBytes: 4096 },
  sizeBytes: 1024 * 1024 * 1024 * 4,
  plannedBytes: 4097,
  attemptedBytes: 4097,
  readBytes: 4097,
  readDurationNs: 1000000,
  errorBlocks: 0,
  blocks: 2,
  segments: [{ offset: 0, readBytes: 4097, durationNs: 1000000 }],
  latencyLt25Lt100Lt250Lt1000Ge1000Ms: [2, 0, 0, 0, 0],
  map: [0, 0],
  grade: {
    version: 'surface-grade/v1',
    policy: newSurfaceRequest().policy,
    level: 'UNKNOWN',
    action: '仅供参考',
    reasons: ['镜像读测'],
  },
}

describe('扫盘与定级', () => {
  it('可搜索入口且不会默认勾选设备或开始读取', () => {
    expect(searchTools('扫盘', 'zh').some((t) => t.target.kind === 'surface')).toBe(true)
    expect(searchTools('Victoria', 'zh').some((t) => t.target.kind === 'surface')).toBe(true)
    const html = renderToStaticMarkup(
      <SurfacePage
        app={{} as WailsApp}
        locale="zh"
        drives={[
          { name: 'Windows (C:)', path: '\\\\.\\C:', sizeHuman: '117.76 GB' },
          { name: '本地磁盘 (G:)', path: '\\\\.\\G:', sizeHuman: '125.00 GB' },
          {
            name: '物理磁盘 2 · UDisk (USB)',
            path: '\\\\.\\PhysicalDrive2',
            sizeHuman: '125.00 GB',
          },
        ]}
        refresh={async () => {}}
        busy={false}
        surface={{
          task: null,
          active: false,
          error: '',
          start: async () => true,
          stop: async () => {},
        }}
      />,
    )
    expect(html).toContain('选择镜像')
    // The volume and its physical disk can have the same capacity.
    expect(html).toContain('<option value="\\\\.\\C:">Windows (C:) · 117.76 GB</option>')
    expect(html).toContain('<option value="\\\\.\\G:">本地磁盘 (G:) · 125.00 GB</option>')
    expect(html).toContain(
      '<option value="\\\\.\\PhysicalDrive2">物理磁盘 2 · UDisk (USB) · 125.00 GB</option>',
    )
    expect(html).toContain('批量检测')
    expect(html).toContain('只检查这份副本')
    expect(html).toContain('不往被测盘写入数据')
    expect(html).toContain('附上 HD Tune / Victoria 截图')
    expect(html).toContain('内置扫盘不会启动 HD Tune')
    for (const text of ['桌面', '个人文档', '安装目录', '其他目录']) expect(html).toContain(text)
    expect(html).toContain('深度复测')
    expect(html).toContain('载入断点')
    expect(html).toContain('载入原批次')
    expect(html).toContain('查看历史报告')
    expect(html).toContain('导入 HD Tune / Victoria')
    expect(html).toContain('沿用此目录和 PDF 设置')
    expect(html).toMatch(/<button(?=[^>]*disabled="")(?=[^>]*type="submit")[^>]*>/)
  })
  it('显示读测范围和独立等级，限定范围结束不会显示全盘合格', () => {
    const html = renderToStaticMarkup(<SurfaceDashboard result={fixture} locale="zh" />)
    expect(html).toContain('限定范围完成')
    expect(html).toContain('UNKNOWN')
    expect(html).not.toContain('符合规则')
    expect(html).toContain('响应时间地图')
    expect(html).toContain('4.1 MB/s')
    expect(html).not.toMatch(/NaN|Infinity/)
    expect(surfacePercent(999999999, 1000000000)).toBe('>99.99%')
    expect(surfacePercent(0, 0)).toBe('—')
    expect(surfaceSpeed(1e6, 1e9)).toBe(1)
  })
  it('反算引擎的时间地图索引，正确处理不足整块的末尾', () => {
    expect(mapRange(fixture, 1)).toEqual({ start: 4096, end: 4097 })
    expect(mapRange(fixture, 2)).toBeNull()
    const r = { ...fixture, plannedBytes: 4096 * 1032 + 1, map: Array(512).fill(0) }
    for (let i = 0; i < 1033; i++) {
      const cell = Math.floor((i * 512) / 1033)
      const range = mapRange(r, cell)!
      expect(range.start).toBeLessThanOrEqual(i * 4096)
      expect(range.end).toBeGreaterThan(i * 4096)
    }
  })
  it('不会将未采集的属性显示为正常零值，NVMe 实测零值会保留', () => {
    const smart = {
      available: true,
      healthy: true,
      source: 'native-nvme',
      mediaErrors: 0,
      percentageUsed: 7,
    }
    const html = renderToStaticMarkup(
      <SurfaceDashboard
        result={{
          ...fixture,
          isDevice: true,
          smartBefore: smart,
          smartAfter: { ...smart, mediaErrors: 1 },
        }}
        locale="zh"
      />,
    )
    expect(html).toContain('介质错误')
    expect(html).toContain('sf-changed')
    expect(html).not.toContain('待映射')
  })
})

it('导入任务单独显示完成数量、导出路径及异常，隐藏读测与断点操作', () => {
  function render(task: Partial<SurfaceTask>) {
    return renderToStaticMarkup(
      <SurfacePage
        app={{} as WailsApp}
        locale="zh"
        drives={[]}
        refresh={async () => {}}
        busy={false}
        surface={{
          task: {
            id: 'import',
            directory: '/reports/import',
            state: 'completed',
            request: newSurfaceRequest(),
            importTotal: 3,
            ...task,
          },
          active: task.state === 'running',
          error: '',
          start: async () => true,
          stop: async () => {},
        }}
      />,
    )
  }
  const running = render({ state: 'running' })
  expect(running).toContain('停止导入')
  expect(running).not.toMatch(/暂停|保存断点|核对检测源|开始只读扫盘/)
  const partial = render({
    state: 'failed',
    imported: 2,
    report: '/reports/import/summary.html',
    error: 'broken.log',
  })
  expect(partial).toContain('部分导入失败 · 已导入 2 / 3')
  expect(partial).toContain('broken.log')
  expect(partial).toContain('打开 HTML 报告')
  expect(partial).toContain('/reports/import')
  expect(partial).toContain('不生成原生硬盘等级')
  expect(partial).not.toContain('打开 PDF')
  expect(render({ imported: 3, pdf: '/reports/import/summary.pdf' })).toContain('打开 PDF')
  expect(render({ imported: 3, state: 'failed' })).toContain('导出未完成')
  expect(render({ imported: 3 })).toContain('导入完成 · 3 / 3')
  expect(render({ state: 'cancelled' })).not.toContain('断点。')
})

it('逐盘显示批量进度和定级，暂停期间允许继续', () => {
  const html = renderToStaticMarkup(
    <SurfacePage
      app={{} as WailsApp}
      locale="zh"
      drives={[]}
      refresh={async () => {}}
      busy={false}
      surface={{
        task: {
          id: 'batch',
          state: 'running',
          paused: true,
          directory: '/reports',
          request: newSurfaceRequest(),
          entries: [
            { source: 'alpha.img', directory: '/reports/001', result: fixture },
            { source: 'beta.img', directory: '/reports/002' },
          ],
        },
        active: true,
        error: '',
        start: async () => true,
        stop: async () => {},
      }}
    />,
  )
  expect(html).toContain('继续读测')
  expect(html).toContain('alpha.img')
  expect(html).toContain('beta.img')
  expect(html).toContain('UNKNOWN')
  expect(html).toContain('等待中')
  expect(html).not.toContain('开始批量扫盘')
})

it('整批续扫要求逐项核实，未确认时禁止提交，确认后按原来源顺序提交', () => {
  const sources = [
    { source: '/fixture/a.img', serial: '' },
    { source: '/dev/mock-02', serial: 'SERIAL-02' },
  ]
  const html = renderToStaticMarkup(
    <SurfaceBatchReview locale="zh" sources={sources} confirmed={[]} onConfirm={() => {}} />,
  )
  expect(html).toContain('/fixture/a.img')
  expect(html).toContain('SERIAL-02')
  expect(html).toContain('0 / 2')
  expect(html).not.toContain('checked=')
  expect(confirmedTargets(sources, [])).toBeNull()
  expect(confirmedTargets(sources, [true])).toBeNull()
  expect(confirmedTargets(sources, [false, true])).toBeNull()
  expect(confirmedTargets(sources.slice(0, 1), [true])).toEqual(sources.slice(0, 1))
  const checked = confirmedTargets(sources, [true, true])
  expect(checked).toEqual(sources)
  expect(checked?.[0]).not.toBe(sources[0])
})

it('批次取消支持整批恢复，能区分沿用记录、未重试和导出异常', () => {
  const html = renderToStaticMarkup(
    <SurfacePage
      app={{} as WailsApp}
      locale="zh"
      drives={[]}
      refresh={async () => {}}
      busy={false}
      surface={{
        task: {
          id: 'batch',
          state: 'cancelled',
          directory: '/reports',
          request: newSurfaceRequest(),
          entries: [
            {
              source: 'a.img',
              directory: '/reports/001',
              result: fixture,
              disposition: 'reused',
              previousDirectory: '/original/001',
              error: '导出 PDF 失败',
            },
            {
              source: 'b.img',
              directory: '/reports/002',
              disposition: 'blocked',
              error: '读测失败',
            },
          ],
        },
        active: false,
        error: '',
        start: async () => true,
        stop: async () => {},
      }}
    />,
  )
  expect(html).toContain('核对并续扫整批')
  expect(html).toContain('沿用原记录')
  expect(html).toContain('保留异常，未重试')
  expect(html).toContain('导出 PDF 失败')
  expect(html).toContain('/original/001')
  expect(html).not.toContain('未获得可安全继续的断点')
})
