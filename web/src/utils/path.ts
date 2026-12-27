/** 虚拟路径工具。虚拟路径总是以 / 开头，根为 "/"。 */
import type { LocationQueryRaw, RouteLocationNormalizedLoaded, RouteLocationRaw } from 'vue-router'
import { USE_HASH_ROUTER } from './routeMode'

export function normalizePath(p: string | null | undefined): string {
  if (!p) return '/'
  const parts = p.split('/').filter((s) => s && s !== '.')
  const out: string[] = []
  for (const s of parts) {
    if (s === '..') out.pop()
    else out.push(s)
  }
  return '/' + out.join('/')
}

export function joinPath(...parts: string[]): string {
  return normalizePath(parts.join('/'))
}

export function splitPath(p: string): string[] {
  return normalizePath(p).split('/').filter(Boolean)
}

export function parentPath(p: string): string {
  const s = splitPath(p)
  s.pop()
  return '/' + s.join('/')
}

export function baseName(p: string): string {
  const s = splitPath(p)
  return s[s.length - 1] ?? ''
}

export function extName(name: string): string {
  const i = name.lastIndexOf('.')
  return i > 0 ? name.slice(i + 1).toLowerCase() : ''
}

/** 路径所属的挂载名（第一级目录） */
export function mountOf(p: string): string {
  return splitPath(p)[0] ?? ''
}

export function isAncestor(ancestor: string, p: string): boolean {
  const a = normalizePath(ancestor)
  const b = normalizePath(p)
  if (a === '/') return true
  return b === a || b.startsWith(a + '/')
}

/** 文件名合法性校验（不含路径分隔符） */
export function validateName(name: string): string | null {
  const n = name.trim()
  if (!n) return '名称不能为空'
  if (n === '.' || n === '..') return '名称不合法'
  if (/[\\/]/.test(n)) return '名称不能包含 / 或 \\'
  if (/[\u0000-\u001f]/.test(n)) return '名称包含非法字符'
  return null
}

/** 逐段编码虚拟路径，拼成 history 路由里的 hash（`#/dir/file`）；根目录返回空串。 */
export function hashOf(path: string): string {
  const p = normalizePath(path)
  if (p === '/') return ''
  return '#/' + splitPath(p).map(encodeURIComponent).join('/')
}

/**
 * 从路由的 hash 还原虚拟路径。
 *
 * hash 里的每一段都是 encodeURIComponent 编出来的，逐段解码；非法转义保持原样，
 * 避免手工改地址栏时抛错。
 */
export function pathFromHash(hash: string | null | undefined): string {
  if (!hash) return '/'
  const raw = hash.startsWith('#') ? hash.slice(1) : hash
  const parts = raw.split('/').filter(Boolean)
  const decoded = parts.map((s) => {
    try {
      return decodeURIComponent(s)
    } catch {
      return s
    }
  })
  return normalizePath('/' + decoded.join('/'))
}

/** 当前路由的虚拟路径：history 模式读 hash，hash 模式读路由参数。 */
export function virtualPath(route: RouteLocationNormalizedLoaded): string {
  if (USE_HASH_ROUTER) {
    const p = route.params.path
    const segs = Array.isArray(p) ? p.map(String) : p ? [String(p)] : []
    return normalizePath('/' + segs.join('/'))
  }
  return pathFromHash(route.hash)
}

/** 文件页路由：history 模式 `/files#/dir`，hash 模式 `#/files/dir`。 */
export function filesRoute(path: string, query?: LocationQueryRaw): RouteLocationRaw {
  return USE_HASH_ROUTER
    ? { name: 'files', params: { path: splitPath(path) }, query }
    : { name: 'files', hash: hashOf(path), query }
}

/** 视频播放路由：history 模式 `/watch#/dir/a.mp4`，hash 模式 `#/watch/dir/a.mp4`。 */
export function watchRoute(path: string, query?: LocationQueryRaw): RouteLocationRaw {
  return USE_HASH_ROUTER
    ? { name: 'watch', params: { path: splitPath(path) }, query }
    : { name: 'watch', hash: hashOf(path), query }
}
