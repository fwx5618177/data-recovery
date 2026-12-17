import type { SurfaceLocations, SurfaceTask } from './surface'

const prefix = 'data-recovery.surface.'
function read<T>(key: string, fallback: T): T {
  try {
    return JSON.parse(localStorage.getItem(prefix + key) ?? 'null') ?? fallback
  } catch {
    return fallback
  }
}
function save(key: string, value: unknown) {
  try {
    localStorage.setItem(prefix + key, JSON.stringify(value))
  } catch {
    /* A read-only webview can still use the on-disk history. */
  }
}
export function defaultOutput(dirs: SurfaceLocations) {
  const choice = read<string>('destination', 'desktop')
  if (choice === 'desktop' || choice === 'documents' || choice === 'install')
    return dirs[choice] || dirs.desktop || dirs.documents || ''
  return typeof choice === 'string' && choice ? choice : dirs.desktop || dirs.documents || ''
}
export function chooseDestination(path: string, dirs: SurfaceLocations) {
  save(
    'destination',
    Object.keys(dirs).find((k) => dirs[k as keyof SurfaceLocations] === path) ?? path,
  )
  rememberFolder(path)
}
export function recentFolders(): string[] {
  const folders = read<string[]>('folders', [])
  return Array.isArray(folders)
    ? folders.filter((f) => typeof f === 'string' && f).slice(0, 12)
    : []
}
export function rememberFolder(path: string) {
  if (path) save('folders', [path, ...recentFolders().filter((f) => f !== path)].slice(0, 12))
}
export function importPins() {
  const pins = read<[string, string][]>('imports', [])
  return Array.isArray(pins)
    ? pins
        .filter((p) => Array.isArray(p) && typeof p[0] === 'string' && /^[\da-f]{64}$/i.test(p[1]))
        .slice(0, 256)
    : []
}
export function rememberTask(task: SurfaceTask) {
  rememberFolder(task.request.output)
  if (task.importTotal && task.indexSHA256) {
    save(
      'imports',
      [
        [task.directory, task.indexSHA256],
        ...importPins().filter(([dir]) => dir !== task.directory),
      ].slice(0, 256),
    )
  }
}
export const resultFile = (dir: string) => dir + (dir.startsWith('/') ? '/' : '\\') + 'result.json'
