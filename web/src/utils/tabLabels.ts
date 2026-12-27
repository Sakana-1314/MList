import type { RouteLocationNormalizedLoaded } from 'vue-router'
import { baseName, normalizePath, parentPath, virtualPath } from './path'

/**
 * 顶部标签的文字：第一行是页面名，第二行（可选）是该页面对应的目录名。
 * 文件、播放、搜索这三个页面都围绕一个目录；其它页面只有页面名。
 */
export interface TabLabel {
  title: string
  subtitle?: string
}

const ALL_DIRS = '全部目录'

function dirLabel(path: string): string {
  return path === '/' ? ALL_DIRS : baseName(path) || ALL_DIRS
}

export function tabLabels(route: RouteLocationNormalizedLoaded): TabLabel {
  switch (route.name) {
    case 'files': {
      const p = virtualPath(route)
      return { title: '文件', subtitle: dirLabel(p) }
    }
    case 'watch': {
      const p = virtualPath(route)
      return { title: baseName(p) || '视频播放', subtitle: dirLabel(parentPath(p)) }
    }
    case 'search': {
      const p = typeof route.query.path === 'string' ? normalizePath(route.query.path) : '/'
      return { title: '搜索', subtitle: dirLabel(p) }
    }
    default:
      return {
        title:
          (typeof route.meta.title === 'string' && route.meta.title) ||
          (typeof route.name === 'string' ? route.name : ''),
      }
  }
}

/** 浏览器标题：文件页显示目录名、播放页显示视频名，其余用路由标题。 */
export function documentTitle(route: RouteLocationNormalizedLoaded): string {
  if (route.name === 'files') return dirLabel(virtualPath(route))
  if (route.name === 'watch') return baseName(virtualPath(route)) || '视频播放'
  return (typeof route.meta.title === 'string' && route.meta.title) || ''
}
