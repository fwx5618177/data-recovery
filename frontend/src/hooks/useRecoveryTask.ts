import { useCallback, useEffect, useRef, useState } from 'react'
import type { RecoveryTask, WailsApp } from '../types/wails'
import { toast } from '../toast'

export function isRunning(task: RecoveryTask | null) {
  return task?.state === 'running' || task?.state === 'stopping' || task?.state === 'finalizing'
}

// The same update may arrive via the event stream and a slower IPC poll.
export function advanceTask(current: RecoveryTask | null, next: RecoveryTask | null) {
  if (
    !current ||
    !next ||
    !isRunning(current) ||
    next.id !== current.id ||
    (current.state === 'stopping' && next.state === 'running') ||
    next.sequence <= current.sequence
  )
    return current
  return next
}

export function useRecoveryTask(
  app: WailsApp | null,
  runtime: Window['runtime'],
  outputDir: string,
  showPage: () => void,
) {
  const [task, setTask] = useState<RecoveryTask | null>(null)
  const starting = useRef(false)
  const active = isRunning(task)
  const id = task?.id

  useEffect(() => {
    if (!app || !runtime || !id || !active) return
    let disposed = false
    const apply = (next: RecoveryTask | null) => {
      if (!disposed) setTask((current) => advanceTask(current, next))
    }
    const off = runtime.EventsOn('recovery:task', apply)
    // A very fast export can finish before StartRecoveryTask resolves.
    const refresh = () =>
      app
        .GetRecoveryTask(id)
        .then(apply)
        .catch(() => {})
    void refresh()
    const timer = setInterval(refresh, 4000)
    return () => {
      disposed = true
      off()
      clearInterval(timer)
    }
  }, [active, id, runtime, app])

  const start = useCallback(
    async (ids: string[], opts: { allowSameDisk?: boolean; archiveByExifDate?: boolean } = {}) => {
      if (!app || !ids.length || !outputDir || active || starting.current) return
      starting.current = true
      try {
        const id = await app.StartRecoveryTask(
          ids,
          outputDir,
          !!opts.allowSameDisk,
          !!opts.archiveByExifDate,
        )
        setTask({ id, state: 'running', sequence: 0, progress: { current: 0, total: ids.length } })
        showPage()
      } catch (err) {
        toast.error('启动恢复失败，' + String(err))
      } finally {
        starting.current = false
      }
    },
    [app, active, outputDir, showPage],
  )

  const stop = useCallback(async () => {
    if (!id || !app || task?.state !== 'running') return
    try {
      await app.StopRecoveryTask(id)
      setTask((t) => (t?.id === id && t.state === 'running' ? { ...t, state: 'stopping' } : t))
    } catch (err) {
      toast.error('停止恢复失败，' + String(err))
    }
  }, [id, app, task?.state])

  const retry = () =>
    start((task?.records ?? []).filter((r) => r.state !== 'success').map((r) => r.fileId))
  const clear = useCallback(() => setTask(null), [])
  return { task, active, start, stop, retry, clear }
}
