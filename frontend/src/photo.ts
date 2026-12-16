import type { FileRecoveryRecord, RecoveredFile } from './types/wails'

export interface FilePreview {
  url: string
  note?: string
}

export function previewImage(file: Pick<RecoveredFile, 'category' | 'extension'>) {
  return (
    file.category?.toLowerCase() === 'image' ||
    /^(jpe?g|jpe|jfif|png|bmp|tiff?|webp|gif|heic|heif|avif|raw|cr[23]|nef|dng|arw|pef|orf|rw2|raf)$/i.test(
      file.extension || '',
    )
  )
}

export function imageLabel(record: FileRecoveryRecord) {
  if (!record.image) return ''
  switch (record.image.status) {
    case 'decoded':
      return record.state === 'success' ? '已解码' : '簇链待核对'
    case 'repaired':
      return '已另存修复版'
    case 'thumbnail':
      return '仅缩略图'
    case 'unverified':
      return '未验证'
    case 'damaged':
      return '原图损坏'
    default:
      return '请核对'
  }
}
