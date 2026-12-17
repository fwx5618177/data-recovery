import { Button, ErrorAlert } from '../ui'
import React, { useState } from 'react'
import type { Locale } from '../catalog'
import { formatSize } from '../formatters'
import type { BackendSmartHealth } from '../drive-adapters'
import {
  mapRange,
  surfacePercent,
  surfaceSpeed,
  type SurfaceAnomaly,
  type SurfaceResult,
} from '../surface'

type Props = { result: SurfaceResult; locale: Locale }
export const statusNames: Record<string, [string, string]> = {
  running: ['读测中', 'Running'],
  cancelled: ['已停止', 'Stopped'],
  failed: ['检测中止', 'Failed'],
  read_errors: ['存在读错', 'Read errors'],
  partial: ['限定范围完成', 'Partial'],
  complete: ['读测完成', 'Finished'],
}

function SurfaceChart({ result: r, locale }: Props) {
  const en = locale === 'en'
  const rows = (r.segments ?? []).map((s) => ({
    ...s,
    speed: surfaceSpeed(s.readBytes, s.durationNs),
  }))
  const peak = Math.max(1, ...rows.map((s) => s.speed))
  const points = rows.map((s, i) => ({
    x: rows.length === 1 ? 0 : (i / (rows.length - 1)) * 600,
    y: 96 - (s.speed / peak) * 90,
  }))
  const line = points.map(({ x, y }) => x + ',' + y).join(' ')
  return (
    <article className="sf-card">
      <div className="sf-actions">
        <h2>{en ? 'Read throughput' : '分段读取速度'}</h2>
        {rows.length > 0 && (
          <span>
            {en ? 'Latest segment' : '最近一段'} · {rows.at(-1)?.speed.toFixed(1)} MB/s
          </span>
        )}
      </div>
      {rows.length ? (
        <svg
          className="sf-chart"
          viewBox="0 0 600 100"
          preserveAspectRatio="none"
          aria-label={en ? 'Throughput by test order' : '按读取次序显示的速度曲线'}
        >
          {[6, 36, 66, 96].map((y) => (
            <line key={y} x1={0} x2={600} y1={y} y2={y} stroke="var(--border)" />
          ))}
          <polygon fill="var(--accent-soft)" points={'0,96 ' + line + ' 600,96'} />
          <polyline fill="none" stroke="var(--accent)" strokeWidth={2} points={line} />
          {points.map(({ x, y }, i) => (
            <circle key={i} cx={x} cy={y} r={3} fill="var(--accent)">
              <title>{'#' + (i + 1) + ' · ' + rows[i].speed.toFixed(1) + ' MB/s'}</title>
            </circle>
          ))}
        </svg>
      ) : (
        <p>{en ? 'Waiting for the first block' : '等待读取首个块'}</p>
      )}
      {rows.length > 0 && (
        <p>
          {en ? 'From first to latest segment' : '按读测次序从左到右'} ·{' '}
          {en ? 'Peak segment' : '分段峰值'} {Math.max(...rows.map((s) => s.speed)).toFixed(1)} MB/s
        </p>
      )}
    </article>
  )
}

function HealthChanges({ result: r, locale }: Props) {
  const en = locale === 'en'
  const samples = [r.smartBefore, r.smartLatest, r.smartAfter]
  const attribute = (id: number, value: number | undefined, h: BackendSmartHealth) =>
    value || h.attributes?.find((a) => a.id === id)?.raw
  const rows: [string, (h: BackendSmartHealth) => number | string | undefined][] = [
    [en ? 'Serial' : '序列号', (h) => h.serial || undefined],
    [en ? 'Temperature (°C)' : '温度 (°C)', (h) => h.temperature || undefined],
    [en ? 'Reallocated' : '已重映射', (h) => attribute(5, h.reallocated, h)],
    [en ? 'Pending' : '待映射', (h) => attribute(197, h.pendingSectors, h)],
    [en ? 'Uncorrectable' : '不可校正', (h) => attribute(198, h.uncorrectableErrors, h)],
    [en ? 'Power-on hours' : '通电小时', (h) => attribute(9, h.powerOnHours, h)],
    [en ? 'NVMe warnings' : 'NVMe 关键警告', (h) => h.criticalWarning],
    [en ? 'Media errors' : '介质错误', (h) => h.mediaErrors],
    [en ? 'Used (%)' : '已用寿命指标 (%)', (h) => h.percentageUsed],
    [en ? 'Spare (%)' : '可用备用空间 (%)', (h) => h.availableSpare],
    [en ? 'Spare threshold (%)' : '备用空间阈值 (%)', (h) => h.spareThreshold],
  ]
  return (
    <article className="sf-card">
      <div className="sf-actions">
        <h2>{en ? 'SMART changes' : 'SMART 变化'}</h2>
        {!!r.peakTemp && (
          <span>
            {en ? 'Peak' : '最高'} {r.peakTemp} °C
          </span>
        )}
      </div>
      {!r.isDevice ? (
        <p>
          {en
            ? 'Images do not contain live SMART data.'
            : '镜像没有实时硬件信息，无法据此评定原盘。'}
        </p>
      ) : (
        <>
          <div className="sf-scroll">
            <table>
              <thead>
                <tr>
                  <th>{r.smartBefore?.model || 'SMART'}</th>
                  <th>{en ? 'Before' : '检测前'}</th>
                  <th>{en ? 'In test' : '检测中'}</th>
                  <th>{en ? 'After' : '检测后'}</th>
                </tr>
              </thead>
              <tbody>
                <tr>
                  <td>{en ? 'Query' : '采集状态'}</td>
                  {samples.map((h, i) => (
                    <td key={i}>{h?.available ? h.source || '✓' : '—'}</td>
                  ))}
                </tr>
                {rows.map(([name, get]) => {
                  const values = samples.map((h) => (h?.available ? get(h) : undefined))
                  if (values.every((v) => v == null)) return null
                  return (
                    <tr key={name}>
                      <td>{name}</td>
                      {values.map((v, i) => (
                        <td
                          key={i}
                          className={
                            i > 0 && v != null && values[0] != null && v !== values[0]
                              ? 'sf-changed'
                              : ''
                          }
                        >
                          {v ?? '—'}
                        </td>
                      ))}
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
          <p>{en ? 'A dash means no measurement.' : '“—” 表示该阶段未获取数据。'}</p>
        </>
      )}
    </article>
  )
}

function ResponseMap({ result: r, locale }: Props) {
  const en = locale === 'en'
  const [selection, setSelection] = useState(-1)
  const range = mapRange(r, selection)
  const counts = [...r.latencyLt25Lt100Lt250Lt1000Ge1000Ms, r.errorBlocks]
  const bins = [
    '<25 ms',
    '25–<100 ms',
    '100–<250 ms',
    '250–<1000 ms',
    '≥1 s',
    en ? 'Read error' : '读错',
  ]
  const describe = (i: number) => {
    const cell = mapRange(r, i)
    return cell ? cell.start.toLocaleString() + ' – ' + (cell.end - 1).toLocaleString() + ' B' : ''
  }
  const inRange = (a: SurfaceAnomaly) =>
    !range || (a.offset < range.end && a.offset + a.requested > range.start)
  const events = [
    ...(r.alerts ?? []).filter(inRange).map((a) => ({ a, type: en ? 'Anomaly' : '异常' })),
    ...(r.retests ?? []).filter(inRange).map((a) => ({ a, type: en ? 'Retest' : '复测' })),
  ]
  return (
    <article className="sf-card">
      <h2>{en ? 'Read latency by position' : '响应时间地图'}</h2>
      <div className="sf-bins">
        {bins.map((label, i) => (
          <span key={i}>
            <i data-bin={i} />
            {label} <b>{counts[i].toLocaleString()}</b>
          </span>
        ))}
        <span>
          <i data-bin={-1} />
          {en ? 'Unread' : '未读'}
        </span>
      </div>
      {r.map?.length ? (
        <>
          <div
            className="sf-map"
            style={{ gridTemplateColumns: 'repeat(' + Math.min(r.map.length, 32) + ', 1fr)' }}
          >
            {r.map.map((bin, i) => (
              <button
                key={i}
                data-bin={bin}
                aria-pressed={selection === i}
                title={describe(i) + ' · ' + (bins[bin] ?? (en ? 'Unread' : '未读'))}
                onClick={() => setSelection(i === selection ? -1 : i)}
              />
            ))}
          </div>
          <p>
            {range ? (
              <>
                {describe(selection)} ·{' '}
                <Button
                  variant="link"
                  className="sf-link"
                  size="small"
                  onClick={() => setSelection(-1)}
                >
                  {en ? 'All regions' : '查看全部区域'}
                </Button>
              </>
            ) : en ? (
              'Each cell shows the slowest measured block. Select a cell for offsets.'
            ) : (
              '每格显示该范围内最慢块的状态，点击可查看精确字节范围。'
            )}
          </p>
        </>
      ) : null}
      {!!events.length && (
        <div className="sf-scroll">
          <table>
            <thead>
              <tr>
                <th>{en ? 'Event' : '记录'}</th>
                <th>{en ? 'Offset (bytes)' : '字节偏移'}</th>
                <th>{en ? 'Read / requested' : '实读 / 请求'}</th>
                <th>{en ? 'Latency' : '耗时'}</th>
                <th>{en ? 'Error' : '错误'}</th>
              </tr>
            </thead>
            <tbody>
              {events.map(({ a, type }, i) => (
                <tr key={i}>
                  <td>{type}</td>
                  <td>{a.offset.toLocaleString()}</td>
                  <td>
                    {formatSize(a.readBytes)} / {formatSize(a.requested)}
                  </td>
                  <td>{(a.latencyNs / 1e6).toFixed(2)} ms</td>
                  <td>{a.error || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {counts[4] + counts[5] > (r.alerts?.length ?? 0) && (
        <p>
          {en
            ? 'See anomalies.jsonl for all recorded anomalies.'
            : '这里只展示部分异常，全部记录见原检测目录的 anomalies.jsonl。'}
        </p>
      )}
    </article>
  )
}

export function SurfaceDashboard({ result: r, locale }: Props) {
  const en = locale === 'en'
  const g = r.grade
  const bins = r.latencyLt25Lt100Lt250Lt1000Ge1000Ms
  const speed = surfaceSpeed(r.readBytes, r.readDurationNs)
  const pct = surfacePercent(r.attemptedBytes, r.plannedBytes)
  return (
    <>
      <article className="sf-card">
        <div className="sf-actions">
          <h2>
            {statusNames[r.status]?.[en ? 1 : 0] ?? r.status} · {pct}
          </h2>
          <span>
            {en ? 'Pass' : '轮次'} {r.pass || 1} / {r.options.passes || 1}
          </span>
          <span>
            {formatSize(r.readBytes)} / {formatSize(r.plannedBytes)}
          </span>
        </div>
        <progress
          aria-label={en ? 'Pass progress' : '本轮进度'}
          value={r.attemptedBytes}
          max={r.plannedBytes || 1}
        />
        <div className="sf-metrics">
          <span>
            {en ? 'Read coverage' : '源盘实读覆盖率'}
            <b>{surfacePercent(r.readBytes, r.sizeBytes)}</b>
          </span>
          <span>
            {en ? 'Mean throughput' : '平均读取速度'}
            <b>{r.readDurationNs ? speed.toFixed(1) + ' MB/s' : '—'}</b>
          </span>
          <span>
            {en ? 'Slow ≥1 s' : '慢块 ≥1 秒'}
            <b>{bins[4].toLocaleString()}</b>
          </span>
          <span>
            {en ? 'Read errors' : '读错块数'}
            <b>{r.errorBlocks.toLocaleString()}</b>
          </span>
        </div>
        {r.error && r.status !== 'cancelled' && <ErrorAlert>{r.error}</ErrorAlert>}
      </article>
      {g && (
        <article className="sf-card sf-assessment">
          <strong data-grade={g.level}>{g.level}</strong>
          <div>
            <h2>{g.action}</h2>
            {g.reasons.map((text, i) => (
              <p key={i}>{text}</p>
            ))}
            <details>
              <summary>
                {en ? 'Grading rules' : '定级依据'} · {g.version}
              </summary>
              <p>
                {en ? 'Slow blocks, review / reject' : '慢块复检 / 拒收'} {g.policy.reviewSlow} /{' '}
                {g.policy.rejectSlow} · {en ? 'F at errors' : 'F 级读错数'} {g.policy.failErrors} ·{' '}
                {en ? 'Wear' : '磨损'} {g.policy.reviewWear}% · {en ? 'Temperature' : '温度'}{' '}
                {g.policy.reviewTemp} °C
              </p>
            </details>
          </div>
        </article>
      )}
      <SurfaceChart result={r} locale={locale} />
      <ResponseMap key={r.pass} result={r} locale={locale} />
      <HealthChanges result={r} locale={locale} />
      {!!r.history?.length && (
        <article className="sf-card">
          <h2>{en ? 'Prior passes' : '前几轮对比'}</h2>
          <div className="sf-scroll">
            <table>
              <thead>
                <tr>
                  <th>{en ? 'Pass' : '轮次'}</th>
                  <th>{en ? 'Read' : '实读'}</th>
                  <th>MB/s</th>
                  <th>≥1 s</th>
                  <th>{en ? 'Read errors' : '读错'}</th>
                  <th>{en ? 'Grade' : '等级'}</th>
                </tr>
              </thead>
              <tbody>
                {r.history.map((s, i) => (
                  <tr key={i}>
                    <td>{s.pass}</td>
                    <td>{formatSize(s.readBytes)}</td>
                    <td>{s.speedMBps.toFixed(1)}</td>
                    <td>{s.slowBlocks}</td>
                    <td>{s.errorBlocks}</td>
                    <td>{s.grade}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </article>
      )}
    </>
  )
}
