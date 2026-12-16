import { expect, it } from 'vitest'
import { imageLabel, previewImage } from './photo'
import type { ImageResult } from './types/wails'

it('routes image formats to backend thumbnails', () => {
  for (const extension of ['JPEG', 'tif', 'WebP', 'heic', 'nef']) {
    expect(previewImage({ extension })).toBe(true)
  }
  expect(previewImage({ category: 'image' })).toBe(true)
  expect(previewImage({ extension: 'pdf' })).toBe(false)
})

it('distinguishes a decoded original from uncertain data and derived copies', () => {
  const label = (status: ImageResult['status'], state = 'partial') =>
    imageLabel({ state, fileId: 'a', fileName: 'pic.jpg', image: { status, detail: '' } })
  expect(label('decoded', 'success')).toBe('已解码')
  expect(label('decoded')).toBe('簇链待核对')
  expect(label('repaired')).toBe('已另存修复版')
  expect(label('thumbnail')).toBe('仅缩略图')
  expect(label('unverified')).toBe('未验证')
  expect(label('damaged')).toBe('原图损坏')
})
