export type WishPlan = {
  kind: 'recover' | 'archive' | 'storage' | 'restore' | 'surface' | 'evidence' | 'clarify'
  planner: string
  driveHint?: string
  digest: string
  keywords?: string[]
  extensions?: string[]
  createdYear?: number
  days?: number
  measureLoad?: boolean
  steps: string[]
  notices: string[]
}
export type FileOption = {
  id: string
  name: string
  originalPath: string
  source: string
  size: number
  createdTime?: string
  isDeleted?: boolean
  reasons: string[] | null
  missing: string[] | null
}
export type WishContent = {
  digest: string
  terms: string[]
  matched: number
  unknown: number
  unsupported: number
  results: {
    id: string
    status: 'matched' | 'not_found' | 'unknown' | 'unsupported'
    method?: string
    matchedTerms: string[] | null
    reason: string
  }[]
}

export const contentTerms = (input: string) =>
  Array.from(
    new Set(
      input
        .split(/[，,\n]/)
        .map((s) => s.trim())
        .filter(Boolean),
    ),
  )

export type WishReview = {
  source: string
  reportPath: string
  digest: string
  matches: FileOption[] | null
  alternatives: FileOption[] | null
  hints: FileOption[] | null
  matchCount: number
  alternativeCount: number
  hintCount: number
  total: number
  warnings: string[] | null
}
export type ColdFile = { root: number; path: string; size: number }
export type WishStorage = {
  inventory: {
    directories: string[]
    digest: string
    files: number
    bytes: number
    requiredParts: number
    access: { recentFiles: number; coldFiles: number; unknownFiles: number }
    coldFiles: number
    coldBytes: number
    skipped: number
    categories: { name: string; files: number; bytes: number; coldBytes: number }[]
    volumes: { directory: string; totalBytes: number; availableBytes: number; cloudHint: string }[]
    recommendations: string[]
  }
  targetBytes: number
  basis: string
  approval?: string
  parts?: string[]
  quotes: {
    product: string
    bytes: number
    priceCents: number
    currency: string
    observed: string
    url: string
  }[]
  ignored: number
  load?: {
    directory: string
    device?: string
    available: boolean
    reason?: string
    interface?: string
    intervalMs?: number
    busyPercent?: number
    readBps?: number
    writeBps?: number
    totalBps?: number
  }[]
}
export type WishArchive = {
  requiredParts: number
  id: string
  files: number
  bytes: number
  parts: { number: number; path: string; sha256: string }[]
}
export type WishOutcome = {
  output: string
  manifest: string
  selection: string
  selected: string[]
  summary?: { success: number; partial: number; failed: number }
}

export const acceptedIDs = (review: WishReview, ids: string[]) => {
  const visible = new Set(
    [...(review.matches ?? []), ...(review.alternatives ?? [])].map((f) => f.id),
  )
  return ids.length > 0 && new Set(ids).size === ids.length && ids.every((id) => visible.has(id))
}

export const validPassword = (secret: string, repeat: string) => {
  const size = new TextEncoder().encode(secret).length
  return secret === repeat && size >= 12 && size <= 1024 && !/[\r\n\0]/.test(secret)
}
