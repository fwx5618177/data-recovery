import React from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
import { describe, expect, it } from 'vitest'
import type { RecoveryTask } from '../types/wails'
import { advanceTask } from '../hooks/useRecoveryTask'
import RecoveryPage from './RecoveryPage'

const noop = () => {}
function render(state: RecoveryTask['state'], current = 2000) {
  return renderToStaticMarkup(
    <RecoveryPage
      state={state}
      progress={{ current, total: 2000 }}
      outputDir="/tmp"
      records={[]}
      onBackToWorkbench={noop}
      onExportReport={noop}
      onNewScan={noop}
      onOpenFolder={noop}
      onRetryFailed={noop}
      onStopRecovery={noop}
    />,
  )
}

describe('恢复终态', () => {
  it.each([1998, 1999, 2000])('活动中 %d/2000 保留停止按钮', (current) => {
    const html = render('running', current)
    expect(html).toContain('停止')
    expect(html).not.toContain('恢复完成')
  })
  it('文件写盘后等待取证附件，禁止迟到的停止请求', () => {
    const markup = render('finalizing')
    expect(markup).toContain('正在生成取证包')
    expect(markup).not.toContain('停止')
    expect(markup).not.toContain('恢复完成')
    const t: RecoveryTask = {
      id: 'active',
      sequence: 1,
      state: 'finalizing',
      progress: { current: 1, total: 1 },
    }
    const failed: RecoveryTask = { ...t, sequence: 2, state: 'failed' }
    expect(advanceTask(t, failed)).toBe(failed)
  })
  it('区分停止请求与终态', () => {
    expect(render('stopping')).toContain('正在停止恢复')
    expect(render('cancelled')).toContain('恢复已取消')
    expect(render('failed')).toContain('恢复失败')
    expect(render('completed')).toContain('恢复完成')
  })
  it('忽略旧任务、过期的轮询和终态后的事件', () => {
    const base: RecoveryTask = {
      id: 'new',
      sequence: 2,
      state: 'running',
      progress: { current: 1, total: 1 },
    }
    const done: RecoveryTask = { ...base, state: 'completed', sequence: 3 }
    expect(advanceTask(base, { ...done, id: 'old' })).toBe(base)
    expect(advanceTask(base, { ...done, sequence: 1 })).toBe(base)
    expect(advanceTask(base, done)).toBe(done)
    expect(advanceTask(done, { ...base, sequence: 4 })).toBe(done)
    expect(advanceTask({ ...base, state: 'stopping' }, { ...base, sequence: 3 })?.state).toBe(
      'stopping',
    )
  })
})
