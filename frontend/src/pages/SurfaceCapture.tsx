import { Button, Checkbox, Input } from '../ui'
import React, { useEffect, useState } from 'react'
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
  const [tool, setTool] = useState('HDTune')
  const [pid, setPid] = useState('')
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
  if (!windows) return null
  const numbers = [
    [tr('进程 ID', 'Process ID'), pid, setPid, 2147483647],
    [tr('截图张数', 'Frames'), count, setCount, 64],
    [tr('间隔（秒）', 'Interval (s)'), interval, setInterval, 3600],
  ] as const
  const invalid =
    (Number(count) - 1) * Number(interval) > 86400 ||
    numbers.some(
      ([, value, , max]) =>
        !Number.isInteger(Number(value)) || Number(value) < 1 || Number(value) > max,
    )
  const plan = preview?.plan
  return (
    <details className="sf-card">
      <summary>
        {tr(
          '连续截图并生成报告 · HD Tune / Victoria',
          'Capture a sequence and generate a report · HD Tune / Victoria',
        )}
      </summary>
      <p>
        {tr(
          '请先在软件中选盘并开始检测。打开任务管理器的“详细信息”查看进程 ID。采集时保持窗口可见且大小不变，截图间隔合计限 24 小时。可选择已导出的日志，或指定本次新日志将保存的位置。',
          'Start the test in the utility. Look up the PID in Task Manager → Details. Keep the window visible at the same size. The total scheduled interval is limited to 24 hours. Choose this test’s existing export or its future log path.',
        )}
      </p>
      <fieldset
        disabled={disabled}
        style={{ border: 0, padding: 0, minWidth: 0 }}
        onChange={() => setPreview(null)}
      >
        <div className="sf-fields sf-capture-fields">
          <label>
            {tr('检测工具', 'Utility')}
            <select value={tool} onChange={(e) => setTool(e.target.value)}>
              <option value="HDTune">HD Tune</option>
              <option>Victoria</option>
            </select>
          </label>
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
        <div className="sf-actions" style={{ marginTop: 12 }}>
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
                if (path)
                  setPreview(
                    await app.PreviewSurfaceCapture(
                      tool,
                      Number(pid),
                      Number(count),
                      Number(interval),
                      path,
                      log,
                      waiting ? Number(timeout) : 0,
                      waiting && finalFrame,
                      pdf,
                    ),
                  )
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
              <b>{plan.title}</b> · PID {plan.processId} · {plan.captureCount} ×{' '}
              {plan.intervalSeconds}s · {plan.pdf ? 'HTML + PDF' : 'HTML'}
            </p>
            <p>
              {plan.executable} · {plan.fileVersion} · {plan.signature}
            </p>
            <p>SHA-256 · {plan.executableSHA256}</p>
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
