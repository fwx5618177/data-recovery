import { describe, expect, it } from 'vitest'
import { contentTerms, acceptedIDs, validPassword, type WishReview } from './wish'

const base = {
  name: '年报.csv',
  source: 'fat',
  originalPath: '',
  size: 100,
  reasons: [],
  missing: [],
}
const review: WishReview = {
  source: 'a.img',
  reportPath: 'scan.json',
  digest: 'a',
  matches: [{ ...base, id: 'a' }],
  alternatives: [{ ...base, id: 'b' }],
  hints: [{ ...base, id: 'c' }],
  warnings: [],
  total: 3,
  matchCount: 1,
  alternativeCount: 1,
  hintCount: 1,
}

describe('storage assistant approval', () => {
  it('keeps a multi-word term together and removes blanks and duplicates', () => {
    expect(contentTerms('年报， 总收入 ,annual report,年报')).toEqual([
      '年报',
      '总收入',
      'annual report',
    ])
    expect(contentTerms(' ，  ')).toEqual([])
  })
  it('accepts only distinct selected IDs and never restores journal hints', () => {
    expect(acceptedIDs(review, [])).toBe(false)
    expect(acceptedIDs(review, ['a', 'a'])).toBe(false)
    expect(acceptedIDs(review, ['c'])).toBe(false)
    expect(acceptedIDs(review, ['b'])).toBe(true)
    expect(acceptedIDs(review, ['a', 'b'])).toBe(true)
  })
  it('validates password length in bytes and requires confirmation', () => {
    expect(validPassword('short', 'short')).toBe(false)
    expect(validPassword('测试口令', '测试口令')).toBe(true)
    expect(validPassword('storage-demo-1', 'storage-demo-2')).toBe(false)
    expect(validPassword('storage-demo-1\n', 'storage-demo-1\n')).toBe(false)
  })
})
