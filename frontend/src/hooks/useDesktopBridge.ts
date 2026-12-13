import { useEffect, useState } from 'react'
import type { WailsApp } from '../types/wails'

// Wails injects the same objects used by its generated forwarding functions.
// A standalone web build can therefore typecheck and bundle without local build artifacts.
export function useDesktopBridge() {
  const [wailsApp, setApp] = useState<WailsApp | null>(null)
  const [wailsRuntime, setRuntime] = useState<Window['runtime']>()
  const [bridgeState, setState] = useState<'loading' | 'ready' | 'error'>('loading')
  useEffect(() => {
    let attempts = 0
    let timer: ReturnType<typeof setTimeout>
    const connect = () => {
      const app = window.go?.appcore?.App ?? window.go?.main?.App
      const runtime = window.runtime
      if (app && runtime?.EventsOn) {
        setApp(app)
        setRuntime(runtime)
        setState('ready')
      } else if (++attempts < 50) timer = setTimeout(connect, 100)
      else setState('error')
    }
    connect()
    return () => clearTimeout(timer)
  }, [])
  return {
    wailsApp,
    wailsRuntime,
    bridgeState,
    bridgeError: bridgeState === 'error' ? '无法连接本地恢复引擎，请从桌面版程序启动。' : '',
  }
}
