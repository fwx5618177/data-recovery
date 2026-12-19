import { Checkbox } from '../ui'
import React from 'react'
import type { SurfaceTarget } from '../surface'
import type { Locale } from '../catalog'

interface Props {
  locale: Locale
  sources: SurfaceTarget[]
  confirmed: boolean[]
  onConfirm: (next: boolean[]) => void
}

// No preselected sources and no "select all" operation. Even the GUI's
// previous batch can be resumed after a mount or device number has changed.
export function SurfaceBatchReview({ locale, sources, confirmed, onConfirm }: Props) {
  const en = locale === 'en'
  return (
    <>
      <p>
        {en
          ? 'Verify each source and device identity. Completed results will be reused. Interrupted reads will continue where safe. Queued sources will start in the new folder.'
          : '请逐项核对来源和设备标识。已完成的结果直接复用，安全断点从上次进度继续，尚未开始的来源在新批次中执行。'}
      </p>
      <div className="sf-scroll">
        <table>
          <thead>
            <tr>
              <th>#</th>
              <th>{en ? 'Original source' : '原检测源'}</th>
              <th>{en ? 'Serial or device ID' : '序列号或硬件标识'}</th>
              <th>{en ? 'Confirm' : '确认'}</th>
            </tr>
          </thead>
          <tbody>
            {sources.map(({ source, serial, deviceId }, i) => (
              <tr key={i} className={confirmed[i] ? 'sf-current' : ''}>
                <td>{i + 1}</td>
                <td className="sf-review-path">{source}</td>
                <td>{serial || deviceId || (en ? 'Image' : '镜像')}</td>
                <td>
                  <Checkbox
                    checked={!!confirmed[i]}
                    aria-label={(en ? 'Verified ' : '已核对 ') + source}
                    onChange={(checked) => {
                      const next = [...confirmed]
                      next[i] = checked
                      onConfirm(next)
                    }}
                  >
                    {en ? 'Verified' : '已核对'}
                  </Checkbox>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <p role="status">
        {en ? 'Verified' : '已核对'} {confirmed.filter(Boolean).length} / {sources.length}
      </p>
    </>
  )
}
