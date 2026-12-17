import { Disc, Layers, RefreshCw } from 'lucide-react'
import { Button } from '../ui'

type SourceActionsProps = {
  en: boolean
  openImage: () => void
  openMulti: () => void
}

export function SourceActions({ en, openImage, openMulti }: SourceActionsProps) {
  return (
    <>
      <Button size="small" onClick={openImage} startIcon={<Disc size={13} />}>
        {en ? 'Open image' : '打开磁盘镜像'}
      </Button>
      <Button size="small" onClick={openMulti} startIcon={<Layers size={13} />}>
        {en ? 'Multi-disk scan' : '多盘并行'}
      </Button>
    </>
  )
}

type RefreshProps = {
  en: boolean
  loading: boolean
  refresh: () => void
}

export function RefreshDrives({ en, loading, refresh }: RefreshProps) {
  return (
    <Button
      variant="ghost"
      size="small"
      loading={loading}
      disabled={loading}
      onClick={refresh}
      startIcon={<RefreshCw size={13} />}
    >
      {en ? 'Refresh' : '刷新'}
    </Button>
  )
}
