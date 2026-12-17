import { Button, Checkbox } from '../ui'
import { FolderOpen } from 'lucide-react'
import type { SurfaceLocations } from '../surface'

type LocationProps = {
  en: boolean
  locations: SurfaceLocations
  output: string
  pdf: boolean
  setOutput: (path: string) => void
  chooseOutput: () => void
  setPDF: (pdf: boolean) => void
}

export function SurfaceLocation({
  en,
  locations,
  output,
  pdf,
  setOutput,
  chooseOutput,
  setPDF,
}: LocationProps) {
  const labels = {
    desktop: en ? 'Desktop' : '桌面',
    documents: en ? 'Documents' : '个人文档',
    install: en ? 'App folder' : '安装目录',
  }
  return (
    <>
      <div className="sf-actions">
        {(['desktop', 'documents', 'install'] as const).map((key) => (
          <Button
            type="button"
            size="small"
            key={key}
            disabled={!locations[key]}
            aria-pressed={!!output && output === locations[key]}
            onClick={() => setOutput(locations[key]!)}
          >
            {labels[key]}
          </Button>
        ))}
        <Button type="button" size="small" onClick={chooseOutput}>
          <FolderOpen size={14} />
          {en ? 'Other folder' : '其他目录'}
        </Button>
        <Checkbox checked={pdf} onChange={(checked) => setPDF(checked)}>
          {en ? 'Include PDF' : '同时生成 PDF'}
        </Checkbox>
      </div>
      <div className="sf-path">
        {output || (en ? 'Choose a report folder' : '请选择报告保存目录')}
      </div>
      <p>
        {en
          ? 'The folder is remembered. Each test creates a subfolder. Keep reports on another physical disk. PDF requires Chrome, Chromium or Edge.'
          : '自动记住保存位置，每次检测新建子目录。报告要存到另一块物理盘。生成 PDF 需要 Chrome、Chromium 或 Edge。'}
      </p>
      {output && output === locations.install && (
        <p>
          {en
            ? 'This folder may require write permission.'
            : '安装目录可能受系统保护，无法写入时请改选其他目录。'}
        </p>
      )}
    </>
  )
}
