import { Button, ErrorAlert } from '../ui'
import React, { useState } from 'react'
import type { Locale } from '../catalog'
import { surfaceActive, surfacePercent, type SurfaceTask } from '../surface'
import { SurfaceDashboard, statusNames } from './SurfaceDashboard'

const dispositions = {
  reused: ['沿用原记录', 'Reused'],
  resumed: ['从断点继续', 'Resumed'],
  pending: ['本次新测', 'New read'],
  blocked: ['保留异常，未重试', 'Blocked, no retry'],
}

interface Props {
  locale: Locale
  task: SurfaceTask
  open: (dir: string) => void
  attach?: (dir: string) => void
}

export function SurfaceBatch({ locale, task, open, attach }: Props) {
  const en = locale === 'en'
  const items = task.entries ?? []
  const [selected, setSelected] = useState(0)
  const current = items[selected]
  const active = surfaceActive(task)
  const finished = items.filter(
    (i) => (i.result && i.result.status !== 'running') || i.error,
  ).length
  return (
    <>
      <article className="sf-card">
        <h2>
          {en ? 'Results' : '已记录'} {finished} / {items.length}
        </h2>
        <div className="sf-scroll">
          <table>
            <thead>
              <tr>
                <th>{en ? 'Source' : '来源'}</th>
                <th>{en ? 'State' : '读测状态'}</th>
                <th>{en ? 'Pass' : '轮次'}</th>
                <th>{en ? 'Coverage' : '实读覆盖率'}</th>
                <th>{en ? 'Read errors' : '读错'}</th>
                <th>≥1 s</th>
                <th>{en ? 'Grade' : '等级'}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item, i) => {
                const r = item.result
                const status = r
                  ? (statusNames[r.status]?.[en ? 1 : 0] ?? r.status)
                  : item.error
                    ? en
                      ? 'Failed'
                      : '失败'
                    : active
                      ? en
                        ? 'Queued'
                        : '等待中'
                      : en
                        ? 'Not run'
                        : '未执行'
                return (
                  <tr key={item.source} className={selected === i ? 'sf-current' : ''}>
                    <td>
                      <Button
                        variant="link"
                        className="sf-link"
                        size="small"
                        aria-pressed={selected === i}
                        onClick={() => setSelected(i)}
                      >
                        {i + 1} · {task.request.targets?.[i]?.serial || item.source}
                      </Button>
                    </td>
                    <td>
                      {status}
                      {item.disposition && (
                        <small className="sf-meta">
                          {dispositions[item.disposition]?.[en ? 1 : 0]}
                        </small>
                      )}
                      {!!item.error && item.result && item.error !== item.result.error && (
                        <small className="sf-meta sf-alert">{en ? 'Task issue' : '任务异常'}</small>
                      )}
                    </td>
                    <td>{r?.pass ?? '—'}</td>
                    <td>{r ? surfacePercent(r.readBytes, r.sizeBytes) : '—'}</td>
                    <td>{r?.errorBlocks ?? '—'}</td>
                    <td>{r?.latencyLt25Lt100Lt250Lt1000Ge1000Ms[4] ?? '—'}</td>
                    <td>{r?.grade?.level ?? '—'}</td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
        {current && (
          <>
            <div className="sf-actions">
              <strong className="sf-path">{current.source}</strong>
              {current.result && !active && attach && (
                <Button size="small" onClick={() => attach(current.directory)}>
                  {en ? 'Attach screenshots to this drive' : '为这块盘附加截图'}
                </Button>
              )}
              {current.result && (
                <Button size="small" onClick={() => open(current.directory)}>
                  {en ? 'Drive records' : '单盘记录'}
                </Button>
              )}
            </div>
            {current.previousDirectory && (
              <p className="sf-path">
                {en ? 'Previous records' : '前次记录'} · {current.previousDirectory}
              </p>
            )}
            {current.checkpoint && (
              <p className="sf-path">
                {en ? 'Load this checkpoint' : '可单独载入该断点'} · {current.checkpoint}
              </p>
            )}
            {current.error && current.error !== current.result?.error && (
              <ErrorAlert>{current.error}</ErrorAlert>
            )}
          </>
        )}
      </article>
      {current?.result && (
        <SurfaceDashboard key={current.source} result={current.result} locale={locale} />
      )}
    </>
  )
}
