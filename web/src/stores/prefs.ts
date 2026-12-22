import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

export type ThemePref = 'auto' | 'light' | 'dark'
export type ViewMode = 'list' | 'grid'

const KEY = 'ml_prefs'

interface PrefsData {
  theme: ThemePref
  viewMode: ViewMode
  siderCollapsed: boolean
  /** 转码视频码率（kbps），取值只能是 2000 / 5000 / 10000 */
  videoBitrate: number
  /** 是否在浏览目录时预缓存视频（提前放进 CDN 与浏览器缓存） */
  precacheVideo: boolean
}

function load(): Partial<PrefsData> {
  try {
    const raw = localStorage.getItem(KEY)
    return raw ? (JSON.parse(raw) as Partial<PrefsData>) : {}
  } catch {
    return {}
  }
}

export const usePrefsStore = defineStore('prefs', () => {
  const saved = load()
  const theme = ref<ThemePref>(saved.theme === 'light' || saved.theme === 'dark' ? saved.theme : 'auto')
  const viewMode = ref<ViewMode>(saved.viewMode === 'grid' ? 'grid' : 'list')
  const siderCollapsed = ref<boolean>(!!saved.siderCollapsed)
  // 服务端只接受这三个码率；旧版本存下的其它值（含 0 = 自动）统一回落到 5 Mbps。
  const BITRATES = [2000, 5000, 10000]
  const videoBitrate = ref<number>(
    BITRATES.includes(Number(saved.videoBitrate)) ? Number(saved.videoBitrate) : 5000,
  )
  // 默认开启：弱网/省流/蜂窝网络下 utils/precache 会自行跳过
  const precacheVideo = ref<boolean>(saved.precacheVideo !== false)

  watch([theme, viewMode, siderCollapsed, videoBitrate, precacheVideo], () => {
    try {
      const data: PrefsData = {
        theme: theme.value,
        viewMode: viewMode.value,
        siderCollapsed: siderCollapsed.value,
        videoBitrate: videoBitrate.value,
        precacheVideo: precacheVideo.value,
      }
      localStorage.setItem(KEY, JSON.stringify(data))
    } catch {
      /* ignore */
    }
  })

  function cycleTheme(): void {
    theme.value = theme.value === 'auto' ? 'light' : theme.value === 'light' ? 'dark' : 'auto'
  }

  return { theme, viewMode, siderCollapsed, videoBitrate, precacheVideo, cycleTheme }
})
