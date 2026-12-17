import { SlidersHorizontal } from 'lucide-react'
import { surfaceModes, type GradePolicy, type SurfaceRequest } from '../surface'

const copy = {
  quick: ['快速', 'Quick', '只读开头，最多 1 GiB，适合初筛', 'Check up to the first GiB'],
  full: ['完整', 'Full', '从头读到尾，适合整盘验收', 'Read all blocks in order'],
  deep: ['深度复测', 'Deep', '读完整盘，再细查慢块和读错区域', 'Read all and retest anomalies'],
  random: ['随机', 'Random', '打乱顺序读完整盘，检查随机访问', 'Read all blocks in shuffled order'],
}

const rules: [keyof GradePolicy, string, string, number][] = [
  ['reviewSlow', '慢块复检数', 'Review slow blocks', 1000000],
  ['rejectSlow', '慢块拒收数', 'Reject slow blocks', 1000000],
  ['failErrors', 'F 级读错数', 'Grade F errors', 10000],
  ['reviewWear', '磨损复检 (%)', 'Review wear (%)', 100],
  ['reviewTemp', '温度复检 (°C)', 'Review °C', 60],
]

type Props = {
  req: SurfaceRequest
  en: boolean
  disabled: boolean
  update: (patch: Partial<SurfaceRequest>) => void
}
export function SurfaceMode({ req, en, disabled, update }: Props) {
  const localeIndex = en ? 1 : 0
  return (
    <fieldset className="sf-card" disabled={disabled}>
      <h2>{en ? 'Read-only test' : '只读检测模式'}</h2>
      <p>
        {en
          ? 'The test reads data, times each block and records read errors. It does not write to the source or repair sectors. Stop if a disk clicks or disconnects repeatedly.'
          : '检测会记录每块数据的读取时间和读错位置，不往被测盘写入数据，也不修复坏道。硬盘有异响、频繁掉线或数据待抢救时，请先停止检测。'}
      </p>
      <div className="sf-modes">
        {surfaceModes.map((mode) => (
          <label key={mode} className={req.mode === mode ? 'sf-selected' : ''}>
            <span>
              <input
                type="radio"
                name="mode"
                value={mode}
                checked={req.mode === mode}
                onChange={() => update({ mode })}
              />
              {copy[mode][localeIndex]}
            </span>
            <small>{copy[mode][localeIndex + 2]}</small>
          </label>
        ))}
      </div>
      <details>
        <summary>
          <SlidersHorizontal size={13} />
          {en ? 'Passes, limits & grading criteria' : '轮次、保护设置与定级阈值'} ·{' '}
          {req.passes || 1}
          {en ? ' pass(es)' : ' 轮'} · {req.blockKiB} KiB
        </summary>
        <div className="sf-fields">
          <label>
            {en ? 'Passes' : '检测轮数'}
            <input
              type="number"
              required
              min={1}
              max={5}
              value={req.passes}
              onChange={(e) => update({ passes: Number(e.target.value) })}
            />
          </label>
          <label>
            {en ? 'Block (KiB)' : '读块 (KiB)'}
            <input
              type="number"
              required
              min={4}
              step={4}
              max={16384}
              value={req.blockKiB}
              onChange={(e) => update({ blockKiB: Number(e.target.value) })}
            />
          </label>
          <label>
            {en ? 'Timeout (s)' : '单块超时 (秒)'}
            <input
              type="number"
              required
              min={1}
              max={600}
              value={req.timeoutSec}
              onChange={(e) => update({ timeoutSec: Number(e.target.value) })}
            />
          </label>
          <label>
            {en ? 'Error limit' : '读错停止数'}
            <input
              type="number"
              required
              min={1}
              max={10000}
              value={req.maxErrors}
              onChange={(e) => update({ maxErrors: Number(e.target.value) })}
            />
          </label>
          <label>
            {en ? 'SMART (s)' : 'SMART 间隔 (秒)'}
            <input
              type="number"
              required
              min={1}
              max={3600}
              value={req.smartIntervalSec}
              onChange={(e) => update({ smartIntervalSec: Number(e.target.value) })}
            />
          </label>
          {rules.map(([key, zh, english, max]) => (
            <label key={key}>
              {en ? english : zh}
              <input
                type="number"
                required
                value={req.policy[key]}
                min={key === 'rejectSlow' ? req.policy.reviewSlow : 1}
                max={max}
                onChange={(e) =>
                  update({ policy: { ...req.policy, [key]: Number(e.target.value) } })
                }
              />
            </label>
          ))}
        </div>
        <p>
          {en
            ? 'A slow block takes at least 1 second. Grading thresholds do not override the 60 °C stop limit.'
            : '慢块按单块耗时 ≥1 秒计算。温度达到 60 °C 时停止读测。定级阈值只影响本次检测。'}
        </p>
      </details>
    </fieldset>
  )
}
