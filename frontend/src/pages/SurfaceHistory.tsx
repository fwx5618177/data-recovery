import { Button, ErrorAlert, Input } from '../ui'
import { useEffect, useState } from 'react'
import { FileSearch, FolderOpen, RefreshCw } from 'lucide-react'
import type { SurfaceHistoryItem, SurfaceLocations } from '../surface'
import { importPins, recentFolders, rememberFolder } from '../surface-history'
import type { WailsApp } from '../types/wails'
import { statusNames } from './SurfaceDashboard'

type Props = {
  app: WailsApp
  en: boolean
  output: string
  locations: SurfaceLocations
  pending: boolean
  run: (action: () => Promise<void>) => Promise<void>
  pickReport: () => void
  openReport: (path: string, screenshots: boolean) => void
}

export function SurfaceHistory({
  app,
  en,
  output,
  locations,
  pending,
  run,
  pickReport,
  openReport,
}: Props) {
  const [folder, setFolder] = useState(recentFolders()[0] || output || '')
  const selected = folder || output
  const [reload, setReload] = useState(0)
  const [error, setError] = useState('')
  const [rows, setRows] = useState<SurfaceHistoryItem[] | null>(null)
  const [filter, setFilter] = useState('')
  const options = Array.from(
    new Set(
      [
        selected,
        output,
        ...recentFolders(),
        locations.desktop,
        locations.documents,
        locations.install,
      ].filter(Boolean),
    ),
  )
  const pins = new Map(importPins())
  useEffect(() => {
    let current = true
    setRows(null)
    setError('')
    if (!selected) {
      setRows([])
      return
    }
    void app
      .ListSurfaceHistory(selected)
      .then((value) => {
        if (current) setRows(value ?? [])
      })
      .catch((e) => {
        if (current) setError(String(e))
      })
    return () => {
      current = false
    }
  }, [selected, reload, app])
  const visible = rows?.filter((row) =>
    [row.source, row.serial, row.grade, row.directory]
      .join(' ')
      .toLowerCase()
      .includes(filter.toLowerCase().trim()),
  )
  return (
    <article className="sf-card">
      <div className="sf-actions">
        <h2>{en ? 'Report history' : '历史报告'}</h2>
        <select
          aria-label={en ? 'Report folder' : '历史报告目录'}
          value={selected}
          onChange={(e) => {
            setFilter('')
            setFolder(e.target.value)
          }}
        >
          {options.map((path) => (
            <option key={path} value={path}>
              {path}
            </option>
          ))}
        </select>
        <Button
          size="small"
          disabled={pending}
          onClick={() => setReload((n) => n + 1)}
          aria-label={en ? 'Refresh history' : '刷新历史记录'}
        >
          <RefreshCw size={13} />
        </Button>
        <Button
          size="small"
          disabled={pending}
          onClick={() =>
            run(async () => {
              const path = await app.SelectDirectory(
                en ? 'Find reports in a folder' : '选择以前保存报告的目录',
              )
              if (path) {
                rememberFolder(path)
                setFolder(path)
                setFilter('')
                setReload((n) => n + 1)
              }
            })
          }
        >
          <FolderOpen size={13} />
          {en ? 'Find folder' : '查找旧目录'}
        </Button>
        <Button size="small" disabled={pending} onClick={pickReport}>
          <FileSearch size={13} />
          {en ? 'Open result.json' : '打开 result.json'}
        </Button>
      </div>
      <p>
        {en
          ? 'Lists up to 256 records in this folder. To review an older test, select its output folder or open result.json.'
          : '列出所选目录中最多 256 份报告。找不到旧记录时，选择之前的保存目录，或直接打开单盘的 result.json。'}
      </p>
      {error ? (
        <ErrorAlert>{error}</ErrorAlert>
      ) : !rows ? (
        <p role="status">{en ? 'Loading…' : '正在读取历史记录…'}</p>
      ) : rows.length === 0 ? (
        <p role="status">{en ? 'No reports in this folder.' : '此目录下暂未找到检测报告。'}</p>
      ) : (
        <>
          <div className="sf-actions">
            <Input
              type="text"
              aria-label={en ? 'Search saved reports' : '搜索历史报告'}
              clearable
              onClear={() => setFilter('')}
              clearLabel={en ? 'Clear search' : '清空搜索'}
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder={
                en ? 'Search source, serial, grade or path' : '搜索设备、序列号、等级或路径'
              }
            />
            <span>
              {visible?.length} / {rows.length}
            </span>
          </div>
          <div className="sf-scroll">
            <table>
              <thead>
                <tr>
                  <th>{en ? 'Saved' : '保存时间'}</th>
                  <th>{en ? 'Source' : '检测源'}</th>
                  <th>{en ? 'Result' : '结果'}</th>
                  <th>{en ? 'Report' : '报告'}</th>
                </tr>
              </thead>
              <tbody>
                {visible?.map((row) => {
                  const pin = pins.get(row.directory)
                  const label = row.external
                    ? row.status === 'complete'
                      ? en
                        ? 'Imported'
                        : '已导入'
                      : en
                        ? 'Incomplete'
                        : '导入不完整'
                    : (statusNames[row.status]?.[en ? 1 : 0] ?? row.status)
                  return (
                    <tr key={row.directory}>
                      <td>{new Date(row.modified).toLocaleString(en ? 'en' : 'zh-CN')}</td>
                      <td className="sf-history-source" title={row.directory}>
                        {row.source}
                        {row.serial && <small className="sf-meta">{row.serial}</small>}
                      </td>
                      <td>
                        {label} {row.grade}{' '}
                        {row.screenshots && (
                          <small className="sf-meta">{en ? 'With screenshots' : '含截图'}</small>
                        )}
                      </td>
                      <td>
                        <div className="sf-actions">
                          {row.resultPath && (
                            <Button
                              disabled={pending}
                              variant="link"
                              className="sf-link"
                              size="small"
                              onClick={() => openReport(row.resultPath!, row.screenshots)}
                            >
                              {en ? 'View' : '查看详情'}
                            </Button>
                          )}
                          {row.external && pin && row.report && (
                            <Button
                              variant="link"
                              className="sf-link"
                              size="small"
                              disabled={pending}
                              onClick={() =>
                                run(() => app.OpenArchivedSurfaceImport(row.directory, pin, false))
                              }
                            >
                              {en ? 'Verify & open' : '核验并打开'}
                            </Button>
                          )}
                          {row.report && (
                            <Button
                              variant="link"
                              className="sf-link"
                              size="small"
                              disabled={pending}
                              onClick={() => run(() => app.ShowInFolder(row.report!))}
                            >
                              {en ? 'Locate HTML' : '定位 HTML'}
                            </Button>
                          )}
                          {row.pdf && (
                            <Button
                              variant="link"
                              className="sf-link"
                              size="small"
                              disabled={pending}
                              onClick={() => run(() => app.ShowInFolder(row.pdf!))}
                            >
                              {en ? 'Locate PDF' : '定位 PDF'}
                            </Button>
                          )}
                        </div>
                      </td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </div>
        </>
      )}
    </article>
  )
}
