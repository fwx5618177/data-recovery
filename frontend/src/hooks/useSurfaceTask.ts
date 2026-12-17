import { useCallback, useEffect, useRef, useState } from 'react'
import { surfaceActive, type SurfaceRequest, type SurfaceTask } from '../surface'
import { rememberTask } from '../surface-history'
import type { WailsApp } from '../types/wails'

type ImportRequest = Pick<SurfaceRequest, 'output' | 'pdf'> & { importFiles: true }

export function useSurfaceTask(app: WailsApp | null) {
  const [task, setTask] = useState<SurfaceTask | null>(null)
  const [error, setError] = useState('')
  const [starting, setStarting] = useState(false)
  const pending = useRef(false)
  const generation = useRef(0)
  const active = surfaceActive(task)

  useEffect(() => {
    if (task && !surfaceActive(task)) rememberTask(task)
  }, [task])

  // Keep tracking across page changes, including when the webview reloads.
  // Poll serially so a slow IPC call cannot overwrite a newer final snapshot.
  useEffect(() => {
    if (!app?.GetSurfaceTask || (task && !active) || starting) return
    let disposed = false
    let timer: ReturnType<typeof setTimeout>
    const version = generation.current
    const refresh = async () => {
      try {
        const next = await app.GetSurfaceTask()
        if (disposed || version !== generation.current) return
        setTask((current) =>
          current?.id === next?.id && current?.state === 'stopping' && next?.state === 'running'
            ? current
            : next,
        )
        if (next) setError('')
        if (!surfaceActive(next)) return
      } catch (e) {
        if (disposed || version !== generation.current) return
        setError(String(e))
      }
      timer = setTimeout(refresh, 1400)
    }
    void refresh()
    return () => {
      disposed = true
      clearTimeout(timer)
    }
  }, [app, task?.id, active, starting])

  const start = useCallback(
    async (request: SurfaceRequest | ImportRequest | { captureApproval: string }) => {
      if (!app || pending.current || active) return false
      pending.current = true
      generation.current++
      setStarting(true)
      setError('')
      try {
        const next =
          'captureApproval' in request
            ? await app.StartSurfaceCapture(request.captureApproval)
            : 'importFiles' in request
              ? await app.StartSurfaceImport(request.output, request.pdf)
              : await app.StartSurfaceTask(request)
        if (!next) return false
        setTask(next)
        return true
      } catch (e) {
        setError(String(e))
        return false
      } finally {
        pending.current = false
        setStarting(false)
      }
    },
    [app, active],
  )

  const stop = useCallback(async () => {
    if (!app || !task || task.state !== 'running') return
    try {
      await app.StopSurfaceTask(task.id)
      setTask((current) =>
        current?.id === task.id && current.state === 'running'
          ? { ...current, state: 'stopping' }
          : current,
      )
    } catch (e) {
      setError(String(e))
    }
  }, [app, task])

  return { task, active: active || starting, start, stop, error }
}
