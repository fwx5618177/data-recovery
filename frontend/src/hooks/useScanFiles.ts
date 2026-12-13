import { startTransition, useCallback, useEffect, useRef, useState } from 'react'
import type { RecoveredFile } from '../types/wails'
import { mergeFileIntoIndex } from '../recovery-helpers'

export function useScanFiles() {
  const [files, setFiles] = useState<RecoveredFile[]>([])
  const index = useRef(new Map<string, RecoveredFile>())
  const pending = useRef<RecoveredFile[]>([])
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const cancelFlush = useCallback(() => {
    if (timer.current) clearTimeout(timer.current)
    timer.current = null
  }, [])
  useEffect(() => cancelFlush, [cancelFlush])
  const replace = useCallback(
    (incoming: RecoveredFile[]) => {
      cancelFlush()
      pending.current = []
      const map = new Map<string, RecoveredFile>()
      for (const f of incoming) if (f?.id) map.set(f.id, f)
      index.current = map
      setFiles(Array.from(map.values()))
    },
    [cancelFlush],
  )
  const flush = useCallback(() => {
    cancelFlush()
    if (!pending.current.length) return
    for (const f of pending.current) mergeFileIntoIndex(index.current, f)
    pending.current = []
    startTransition(() => setFiles(Array.from(index.current.values())))
  }, [cancelFlush])
  const enqueue = useCallback(
    (payload: RecoveredFile | RecoveredFile[]) => {
      for (const f of Array.isArray(payload) ? payload : [payload])
        if (f?.id) pending.current.push(f)
      if (timer.current) return
      const n = index.current.size
      timer.current = setTimeout(
        flush,
        n >= 50000 ? 5000 : n >= 10000 ? 2000 : n >= 2000 ? 500 : 200,
      )
    },
    [flush],
  )
  return { files, replace, flush, enqueue }
}
