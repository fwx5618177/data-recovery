import { Button, Checkbox, Input } from '../ui'
import React, { useEffect, useRef, useState } from 'react'
import type { WailsApp } from '../types/wails'

type Props = {
  destination: React.ReactNode
  pdf: boolean
  output: string
  app: WailsApp
  en: boolean
  disabled: boolean
  start: (approval: string) => Promise<void>
  run: (action: () => Promise<void>) => Promise<void>
}

export function SurfaceCapture({ app, en, disabled, start, run, output, pdf, destination }: Props) {
  const tr = (zh: string, english: string) => (en ? english : zh)
  const [windows, setWindows] = useState(false)
  const [candidates, setCandidates] = useState<
    Awaited<ReturnType<WailsApp['ListSurfaceCaptureWindows']>>
  >([])
  const [pid, setPid] = useState(0)
  const [searching, setSearching] = useState(false)
  const [problem, setProblem] = useState('')
  const generation = useRef(0)
  const selected = candidates.find((item) => item.processId === pid)
  const tool = selected?.tool ?? ''
  const [count, setCount] = useState('3')
  const [interval, setInterval] = useState('30')
  const [log, setLog] = useState('')
  const [finalFrame, setFinalFrame] = useState(true)
  const [waiting, setWaiting] = useState(false)
  const [timeout, setTimeoutSeconds] = useState('300')
  const [preview, setPreview] = useState<Awaited<
    ReturnType<WailsApp['PreviewSurfaceCapture']>
  > | null>(null)
  useEffect(() => {
    let current = true
    void Promise.resolve(app.Platform?.())
      .then((os) => {
        if (current) setWindows(os === 'windows')
      })
      .catch(() => {})
    return () => {
      current = false
    }
  }, [app])
  useEffect(() => setPreview(null), [output, pdf])
  function clearSelection() {
    setPid(0)
    setPreview(null)
    setLog('')
    setWaiting(false)
  }
  async function findWindows() {
    const id = ++generation.current
    clearSelection()
    setCandidates([])
    setSearching(true)
    setProblem('')
    try {
      const matches = await app.ListSurfaceCaptureWindows()
      if (generation.current !== id) return
      setCandidates(matches)
      if (matches.length === 1) setPid(matches[0].processId)
    } catch (e) {
      if (generation.current === id) setProblem(String(e))
    } finally {
      if (generation.current === id) setSearching(false)
    }
  }
  if (!windows) return null
  const numbers = [
    [tr('截图张数', 'Frames'), count, setCount, 64],
    [tr('间隔（秒）', 'Interval (s)'), interval, setInterval, 3600],
  ] as const
  const invalid =
    !selected ||
    searching ||
    (Number(count) - 1) * Number(interval) > 86400 ||
    numbers.some(
      ([, value, , max]) =>
        !Number.isInteger(Number(value)) || Number(value) < 1 || Number(value) > max,
    )
  const plan = preview?.plan
  return (
    <details
      className="sf-card"
      onToggle={(e) => {
        if (e.target !== e.currentTarget) return
        if (e.currentTarget.open) void findWindows()
        else {
          ++generation.current
          clearSelection()
        }
      }}
    >
      <summary>
        {tr(
          '连续截图并生成报告 · HD Tune / Victoria',
          'Capture a sequence and generate a report · HD Tune / Victoria',
        )}
      </summary>
      <p>
        {tr(
          '先在 HD Tune 或 Victoria 选好硬盘并开始检测，保持窗口可见，采集期间不要切换硬盘或调整窗口大小。选中窗口后预览并确认，软件会自动截图并生成报告。',
          'Start a test in HD Tune or Victoria. Keep the window visible and the same size, without switching drives. Select the window, preview and confirm to capture and generate a report.',
        )}
      </p>
      <fieldset
        disabled={disabled}
        style={{ border: 0, padding: 0, minWidth: 0 }}
        onChange={() => setPreview(null)}
      >
        <div className="sf-actions">
          <strong>{tr('检测窗口', 'Test window')}</strong>
          <Button size="small" type="button" disabled={searching} onClick={findWindows}>
            {searching ? tr('正在查找…', 'Searching…') : tr('刷新窗口', 'Refresh windows')}
          </Button>
        </div>
        <div role="status">
          {!searching && !candidates.length && (
            <p>
              {problem ||
                tr(
                  '未找到可采集窗口。请打开或还原检测窗口，再点“刷新窗口”。若检测工具以管理员身份运行，请以相同权限打开本软件。',
                  'No eligible window. Open or restore the utility, match its permission level and refresh.',
                )}{' '}
              {tr(
                '已有截图或日志可用上方“导入 HD Tune / Victoria”。',
                'Already have screenshots or logs? Use Import HD Tune / Victoria above.',
              )}
            </p>
          )}
          {candidates.length > 1 && !selected && (
            <p>{tr('请选择对应硬盘的窗口。', 'Select the window for the drive under test.')}</p>
          )}
        </div>
        {candidates.map((item) => (
          <label key={item.processId} className="sf-capture-window">
            <input
              type="radio"
              name="capture-window"
              checked={pid === item.processId}
              onChange={() => {
                clearSelection()
                setPid(item.processId)
              }}
            />
            {item.title}
            {candidates.some((other) => other !== item && other.title === item.title) && (
              <small>
                {' '}
                · {tr('启动于', 'Started')} {new Date(item.startedUTC).toLocaleTimeString()}
              </small>
            )}
          </label>
        ))}
        <p>
          {tr(
            '默认每 30 秒一张，共 3 张。可调整张数和间隔，总时长不超过 24 小时。',
            'By default, 3 shots at 30-second intervals. Adjust within 24 hours.',
          )}
        </p>
        <div className="sf-fields sf-capture-fields">
          {numbers.map(([label, value, set, max]) => (
            <label key={label}>
              {label}
              <input
                type="number"
                min={1}
                max={max}
                value={value}
                onChange={(e) => set(e.target.value)}
              />
            </label>
          ))}
        </div>
        <div className="sf-destination">{destination}</div>
        <details className="sf-log-options">
          <summary>
            {tr('附加检测日志（可选）', 'Include a test log (optional)')}
            {log && ' ✓'}
          </summary>
          <p>
            {tr(
              '可关联已有日志，或等待检测工具导出新文件。请使用同一块盘、同一次检测的日志。',
              'Select an existing log or wait for a new export from this test on this drive.',
            )}
          </p>
          <div className="sf-actions">
            <Checkbox
              checked={waiting}
              onChange={(checked) => {
                setWaiting(checked)
                setLog('')
              }}
            >
              {tr('等待新导出的日志', 'Wait for a new log')}
            </Checkbox>
            {waiting && (
              <>
                <Input
                  type="text"
                  aria-label={tr('新日志路径', 'New log path')}
                  value={log}
                  placeholder={tr(
                    '新日志绝对路径（文件须尚不存在）',
                    'Absolute path of a new log file',
                  )}
                  onChange={(e) => setLog(e.target.value)}
                />
                <Checkbox checked={finalFrame} onChange={(checked) => setFinalFrame(checked)}>
                  {tr('日志就绪后拍最后一张', 'Take the last frame when the export is ready')}
                </Checkbox>
                <label>
                  {tr('最长等待秒数', 'Timeout (s)')}
                  <input
                    type="number"
                    min="2"
                    max="86400"
                    value={timeout}
                    onChange={(e) => setTimeoutSeconds(e.target.value)}
                  />
                </label>
              </>
            )}
            {!waiting && (
              <Button
                size="small"
                onClick={() =>
                  run(async () => {
                    const path = await app.SelectFile(
                      tr('选择同一检测的日志', 'Choose a log from this test'),
                      tool,
                      '*.log;*.txt;*.csv;*.json',
                    )
                    if (path) {
                      setPreview(null)
                      setLog(path)
                    }
                  })
                }
              >
                {tr('关联日志（可选）', 'Attach a log (optional)')}
              </Button>
            )}
            {!waiting && log && (
              <>
                <span className="sf-path">{log}</span>
                <Button
                  size="small"
                  onClick={() => {
                    setPreview(null)
                    setLog('')
                  }}
                >
                  {tr('移除', 'Remove')}
                </Button>
              </>
            )}
          </div>
        </details>
        <div className="sf-actions" style={{ marginTop: 12 }}>
          <Button
            size="small"
            disabled={
              invalid ||
              (waiting &&
                (!log.trim() ||
                  !Number.isInteger(Number(timeout)) ||
                  Number(timeout) < 2 ||
                  Number(timeout) > 86400))
            }
            onClick={() =>
              run(async () => {
                setPreview(null)
                const path =
                  output ||
                  (await app.SelectDirectory(
                    tr('选择截图与报告的保存位置', 'Choose a destination for captures and reports'),
                  ))
                const id = generation.current
                if (path && selected) {
                  const next = await app.PreviewSurfaceCapture(
                    tool,
                    pid,
                    Number(count),
                    Number(interval),
                    path,
                    log,
                    waiting ? Number(timeout) : 0,
                    waiting && finalFrame,
                    pdf,
                  )
                  if (id !== generation.current) return
                  if (next.plan.processId !== pid || next.plan.startedUTC !== selected.startedUTC) {
                    throw Error(
                      tr(
                        '检测窗口已更换，请刷新窗口并重新选择。',
                        'Window changed. Refresh and select again.',
                      ),
                    )
                  }
                  setPreview(next)
                }
              })
            }
          >
            {output
              ? tr('预览采集计划', 'Preview capture')
              : tr('选择目录并预览', 'Choose folder and preview')}
          </Button>
        </div>
        {preview && plan && (
          <div className="sf-path" style={{ overflowWrap: 'anywhere' }}>
            <p>
              <b>{plan.title}</b> · {plan.captureCount} × {plan.intervalSeconds}s ·{' '}
              {plan.pdf ? 'HTML + PDF' : 'HTML'}
            </p>
            <details>
              <summary>{tr('查看程序和文件校验信息', 'Program and file verification')}</summary>
              <p>
                {plan.executable} · {plan.fileVersion} · {plan.signature}
              </p>
              <p>SHA-256 · {plan.executableSHA256}</p>
            </details>
            {plan.log && (
              <p>
                {plan.log} ·{' '}
                {plan.waitLogSeconds
                  ? plan.finalFrame
                    ? tr(
                        '最多等待 ' + plan.waitLogSeconds + ' 秒，日志就绪后拍最后一张并导入',
                        'Wait up to ' +
                          plan.waitLogSeconds +
                          's for the export before the final frame and import.',
                      )
                    : tr(
                        `截图后最多等待 ` + plan.waitLogSeconds + ' 秒，导入前无法核实文件内容',
                        'Wait up to ' +
                          plan.waitLogSeconds +
                          's after capture. Contents are unknown until export.',
                      )
                  : 'SHA-256 ' + plan.logSHA256}
              </p>
            )}
            <p>{plan.output}</p>
            <p>{plan.importOutput}</p>
            <Button
              variant="solid"
              size="small"
              onClick={() =>
                run(async () => {
                  setPreview(null)
                  await start(preview.approval)
                })
              }
            >
              {plan.waitLogSeconds
                ? tr(
                    '允许自动导入这个新文件并开始采集',
                    'Allow import of this future log and start',
                  )
                : plan.log
                  ? tr(
                      '确认日志和窗口属于同一次检测，开始采集',
                      'Confirm this log matches the window and start',
                    )
                  : tr('确认窗口并开始采集', 'Confirm window and start')}
            </Button>
          </div>
        )}
      </fieldset>
    </details>
  )
}
