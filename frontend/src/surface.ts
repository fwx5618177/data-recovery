import type { BackendSmartHealth } from './drive-adapters'

export const surfaceModes = ['quick', 'full', 'deep', 'random'] as const
type Mode = (typeof surfaceModes)[number]

export interface GradePolicy {
  reviewSlow: number
  rejectSlow: number
  failErrors: number
  reviewWear: number
  reviewTemp: number
}

export interface SurfaceTarget {
  deviceId?: string
  source: string
  serial: string
}

export interface SurfaceBatchPlan {
  request: SurfaceRequest
  sources: SurfaceTarget[]
}

export function confirmedTargets(
  sources: SurfaceTarget[],
  confirmed: boolean[],
): SurfaceTarget[] | null {
  if (
    sources.length < 1 ||
    sources.length > 64 ||
    sources.some((s, i) => !s.source || confirmed[i] !== true)
  )
    return null
  return sources.map((item) => ({ ...item }))
}

export type SurfaceLocations = Partial<Record<'desktop' | 'documents' | 'install', string>>

export interface SurfaceHistoryItem {
  directory: string
  resultPath?: string
  source: string
  serial?: string
  grade?: string
  status: string
  modified: number
  screenshots: boolean
  external: boolean
  report?: string
  pdf?: string
}

export interface SurfaceRequest {
  deviceId?: string
  attachScreenshots?: boolean
  resumeBatch?: string
  limitBytes?: number
  targets?: SurfaceTarget[]
  jobs?: number
  source: string
  output: string
  mode: Mode
  passes: number
  serial: string
  blockKiB: number
  timeoutSec: number
  maxErrors: number
  resumeFrom: string
  pdf: boolean
  smartIntervalSec: number
  requireSmart: boolean
  policy: GradePolicy
}

export const newSurfaceRequest = (): SurfaceRequest => ({
  source: '',
  output: '',
  mode: 'full',
  passes: 1,
  serial: '',
  blockKiB: 1024,
  timeoutSec: 10,
  maxErrors: 16,
  resumeFrom: '',
  pdf: false,
  smartIntervalSec: 60,
  requireSmart: false,
  policy: { reviewSlow: 1, rejectSlow: 16, failErrors: 3, reviewWear: 90, reviewTemp: 55 },
})

export interface SurfaceAnomaly {
  offset: number
  requested: number
  readBytes: number
  latencyNs: number
  error?: string
}

export interface SurfaceResult {
  source: string
  id: string
  isDevice: boolean
  status: string
  error?: string
  smartBefore?: BackendSmartHealth
  smartLatest?: BackendSmartHealth
  smartAfter?: BackendSmartHealth
  options: { mode?: Mode; passes?: number; blockBytes: number }
  sizeBytes: number
  plannedBytes: number
  attemptedBytes: number
  readBytes: number
  readDurationNs: number
  errorBlocks: number
  blocks: number
  peakTemp?: number
  pass?: number
  history?: {
    pass: number
    readBytes: number
    speedMBps: number
    slowBlocks: number
    errorBlocks: number
    grade: string
  }[]
  segments: { offset: number; readBytes: number; durationNs: number }[] | null
  latencyLt25Lt100Lt250Lt1000Ge1000Ms: number[]
  map?: number[]
  alerts?: SurfaceAnomaly[]
  retests?: SurfaceAnomaly[]
  grade?: {
    version: string
    policy: GradePolicy
    level: string
    action: string
    reasons: string[]
  }
}

export interface SurfaceEntry {
  disposition?: 'reused' | 'resumed' | 'pending' | 'blocked'
  previousDirectory?: string
  source: string
  directory: string
  result?: SurfaceResult
  error?: string
  checkpoint?: string
}

export interface SurfaceTask {
  screenshotCount?: number
  captureDirectory?: string
  logCoverage?: 'unknown' | 'incomplete' | 'reported-end' | 'conflict'
  captureSHA256?: string
  receiptSHA256?: string
  batchDirectory?: string
  importTotal?: number
  indexSHA256?: string
  imported?: number
  entries?: SurfaceEntry[]
  paused?: boolean
  id: string
  state: 'running' | 'stopping' | 'cancelled' | 'completed' | 'failed'
  directory: string
  request: SurfaceRequest
  result?: SurfaceResult
  checkpoint?: string
  report?: string
  pdf?: string
  error?: string
}

export function surfaceActive(task: SurfaceTask | null): boolean {
  return task?.state === 'running' || task?.state === 'stopping'
}

// Keep read coverage distinct from task progress. Rounding a failed last byte
// or a range-limited scan up to "100%" would be misleading.
export function surfacePercent(n: number, total: number): string {
  if (total <= 0) return '—'
  if (n === total) return '100%'
  if (n === 0) return '0%'
  const value = (n / total) * 100
  return value >= 99.995 ? '>99.99%' : value < 0.005 ? '<0.01%' : value.toFixed(2) + '%'
}

export function surfaceSpeed(bytes: number, durationNs: number): number {
  return durationNs > 0 ? (bytes * 1000) / durationNs : 0
}

// The engine maps block i into floor(i * cells / blocks), including the
// possibly short last block. Invert that partition for [start, end) offsets.
export function mapRange(
  r: Pick<SurfaceResult, 'plannedBytes' | 'options' | 'map'>,
  index: number,
) {
  const cells = r.map?.length ?? 0
  if (index < 0 || index >= cells) return null
  const block = r.options.blockBytes
  const count = Math.ceil(r.plannedBytes / block)
  const edge = (n: number) => Math.min(r.plannedBytes, Math.ceil((n * count) / cells) * block)
  return { start: edge(index), end: edge(index + 1) }
}
