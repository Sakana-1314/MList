import { ref, watch } from 'vue'
import type { RouteLocationNormalizedLoaded, Router } from 'vue-router'
import { activeKeyAfterClose, closeTab, evictedKeys, MAX_APP_TABS, upsertTab, type AppTab } from '@/utils/appTabs'
import { filesRoute } from '@/utils/path'
import { tabLabels } from '@/utils/tabLabels'

/**
 * 顶部标签页状态（标签列表 + 每个标签的实例代号）。
 *
 * - 标签按路由名去重：同一页面无论带什么查询参数（搜索条件、文件目录）都只有一个标签，
 *   但标签会记录该页最后一次的完整地址，切回来时连浏览位置一起还原。
 * - 标签页的页面实例由 `MainLayout` 的 keep-alive 保留，切标签不重新请求数据。
 * - 关闭标签时把该页的实例代号 +1，下次打开是全新实例（不会看到上次关掉时的旧数据）。
 * - 标签列表存 sessionStorage：刷新页面后仍保留打开的标签，关掉浏览器则自然清空。
 */

const STORAGE_KEY = 'mlist.tabs.v1'

/** 进标签页的路由：有标题、且不是登录 / 分享这类公共页或明确排除的页面。 */
export function isTabRoute(route: RouteLocationNormalizedLoaded): boolean {
  return Boolean(route.meta.title) && !route.meta.public
}

function readStoredTabs(): AppTab[] {
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    const seen = new Set<string>()
    return parsed
      .filter((item): item is Partial<AppTab> => {
        if (!item || typeof item !== 'object') return false
        const tab = item as Partial<AppTab>
        if (typeof tab.key !== 'string' || typeof tab.title !== 'string' || typeof tab.path !== 'string') return false
        if (!tab.key || seen.has(tab.key)) return false
        seen.add(tab.key)
        return true
      })
      .map((tab) => ({
        key: tab.key as string,
        title: tab.title as string,
        subtitle: typeof tab.subtitle === 'string' ? tab.subtitle : undefined,
        path: tab.path as string,
      }))
  } catch {
    return []
  }
}

const tabs = ref<AppTab[]>(readStoredTabs())
const activeKey = ref<string | null>(null)
/** 每个标签的实例代号：变一次就换一个 keep-alive 缓存键，等于强制重新挂载。 */
const tokens = ref<Record<string, number>>({})

watch(
  tabs,
  (value) => {
    try {
      sessionStorage.setItem(STORAGE_KEY, JSON.stringify(value))
    } catch {
      // 隐私模式 / 存储被禁用：标签只留在内存里，不影响使用
    }
  },
  { deep: true },
)

/** 当前标签的 keep-alive 缓存键（页面 + 实例代号）。 */
export function tabCacheKey(key: string): string {
  return `${key}#${tokens.value[key] ?? 0}`
}

/** 让某个页面下次挂载时重新初始化（关闭标签 / 被 FIFO 淘汰时使用）。 */
function invalidate(key: string): void {
  tokens.value = { ...tokens.value, [key]: (tokens.value[key] ?? 0) + 1 }
}

/** 路由变化 → 打开 / 更新对应标签。 */
export function trackRoute(route: RouteLocationNormalizedLoaded): void {
  if (!isTabRoute(route) || typeof route.name !== 'string') {
    // 离开到不是标签页的页面（如 404）：取消所有标签的激活态，
    // 否则标签栏会同时出现「上一个标签」和「当前页签」两条激活态。
    activeKey.value = null
    return
  }
  const key = route.name
  const label = tabLabels(route)
  const before = tabs.value
  tabs.value = upsertTab(before, {
    key,
    title: label.title,
    subtitle: label.subtitle,
    path: route.fullPath,
  })
  activeKey.value = key
  // 超过上限被挤掉的标签：下次打开重新加载，避免看到早已离开的旧状态
  for (const evicted of evictedKeys(before, tabs.value)) invalidate(evicted)
}

/** 点击标签：跳到该标签最后停留的地址。 */
export function activateTab(router: Router, key: string): void {
  const tab = tabs.value.find((item) => item.key === key)
  if (!tab) return
  if (tab.path === router.currentRoute.value.fullPath) {
    activeKey.value = key
    return
  }
  // 激活态由 trackRoute 在导航成功后统一写入：导航被守卫拦下时不能提前把别的标签标成激活，
  // 否则标签栏与页面内容对不上。
  void router.push(tab.path)
}

/**
 * 关闭标签：
 * - 关的不是当前页 → 只移除，当前页不变；
 * - 关的是当前页 → 跳到右邻居，其次左邻居；
 * - 只剩一个标签时不允许关闭（页面总得有个落脚点）。
 * 关闭后把该页的实例代号 +1：下次打开是全新实例。代号在导航完成后再自增，
 * 否则当前页会先按新键重新挂载一次（白跑一遍初始化请求）。
 */
export function closeAppTab(router: Router, key: string): void {
  if (tabs.value.length <= 1) return
  const nextKey = activeKeyAfterClose(tabs.value, key, activeKey.value)
  const nextTab = tabs.value.find((item) => item.key === nextKey)
  const stayed = nextKey === activeKey.value
  tabs.value = closeTab(tabs.value, key)
  if (stayed) {
    invalidate(key)
    return
  }
  activeKey.value = nextKey
  void (nextTab ? router.push(nextTab.path) : Promise.resolve()).finally(() => invalidate(key))
}

/** 关闭其他标签：只留当前激活的那一枚；当前页不是标签时关掉全部标签。 */
export function closeOtherTabs(): void {
  const keep = activeKey.value
  const removed = tabs.value.filter((tab) => tab.key !== keep)
  if (!removed.length) return
  tabs.value = tabs.value.filter((tab) => tab.key === keep)
  for (const tab of removed) invalidate(tab.key)
}

/**
 * 关闭全部标签：
 * - 当前页本身是标签页 → 回到文件页（路由守卫会把它作为新标签打开），标签栏不会空掉；
 * - 当前页不是标签页（404）→ 留在原页，标签栏末尾仍显示当前页签。
 */
export function closeAllTabs(router: Router): void {
  const keys = tabs.value.map((tab) => tab.key)
  if (!keys.length) return
  const stayingOnTab = keys.includes(String(router.currentRoute.value.name ?? ''))
  tabs.value = []
  activeKey.value = null
  for (const key of keys) invalidate(key)
  if (!stayingOnTab) return
  // 回到文件页；已经停在文件页时这次导航是「重复导航」，标签不会自动重开，
  // 所以结束后统一按当前路由补一次标签，保证标签栏不会空掉。
  void router.replace(filesRoute('/')).finally(() => trackRoute(router.currentRoute.value))
}

/** 退出登录 / 换账号：标签全部作废。 */
export function resetAppTabs(): void {
  for (const tab of tabs.value) invalidate(tab.key)
  tabs.value = []
  activeKey.value = null
}

/**
 * 移除一个标签但不触发导航（用于目标已失效的页面，例如播放的视频被删除）。
 * 调用方负责把路由跳到别的页面。
 */
export function dropAppTab(key: string): void {
  if (!tabs.value.some((tab) => tab.key === key)) return
  tabs.value = tabs.value.filter((tab) => tab.key !== key)
  invalidate(key)
  if (activeKey.value === key) activeKey.value = null
}

/** 改写一个标签记录的地址（不改路由，只用于修正「文件标签指向了视频文件」这类过期记录）。 */
export function replaceTabPath(key: string, from: string, to: string): void {
  const index = tabs.value.findIndex((tab) => tab.key === key && tab.path === from)
  if (index < 0) return
  const next = tabs.value.slice()
  next[index] = { ...next[index]!, path: to }
  tabs.value = next
}

export function useAppTabs() {
  return { tabs, activeKey, max: MAX_APP_TABS, tabCacheKey }
}

/** 重新导出上限：布局层的 keep-alive 与标签数必须同一个数。 */
export { MAX_APP_TABS }
