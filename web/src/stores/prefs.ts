import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

export type ThemePref = 'auto' | 'light' | 'dark'
export type ViewMode = 'list' | 'grid'
/** 视频画质偏好：原画直连，或转码档位（与后端 Quality 一致） */
export type VideoQualityPref = 'direct' | 'original' | '1080p' | '720p' | '480p'

const KEY = 'ml_prefs'
const VIDEO_QUALITIES: readonly VideoQualityPref[] = ['direct', 'original', '1080p', '720p', '480p']
const VIDEO_RATES = [0.5, 0.75, 1, 1.25, 1.5, 2] as const

interface PrefsData {
  theme: ThemePref
  viewMode: ViewMode
  siderCollapsed: boolean
  /** 转码视频码率（kbps），取值只能是 2000 / 5000 / 10000 */
  videoBitrate: number
  /** 是否在浏览目录时预缓存视频（提前放进 CDN 与浏览器缓存） */
  precacheVideo: boolean
  /** 上次选的画质，打开其它视频时沿用 */
  videoQuality: VideoQualityPref
  /** 音量（0–1）与静音状态，跨视频沿用 */
  videoVolume: number
  videoMuted: boolean
  /** 倍速，跨视频沿用 */
  videoRate: number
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
  // 默认原画直连，与旧版本行为一致
  const videoQuality = ref<VideoQualityPref>(
    VIDEO_QUALITIES.includes(saved.videoQuality as VideoQualityPref) ? (saved.videoQuality as VideoQualityPref) : 'direct',
  )
  const savedVolume = Number(saved.videoVolume)
  const videoVolume = ref<number>(
    Number.isFinite(savedVolume) && savedVolume >= 0 && savedVolume <= 1 ? savedVolume : 1,
  )
  const videoMuted = ref<boolean>(saved.videoMuted === true)
  const savedRate = Number(saved.videoRate)
  const videoRate = ref<number>(
    VIDEO_RATES.includes(savedRate as (typeof VIDEO_RATES)[number]) ? savedRate : 1,
  )

  watch(
    [theme, viewMode, siderCollapsed, videoBitrate, precacheVideo, videoQuality, videoVolume, videoMuted, videoRate],
    () => {
      try {
        const data: PrefsData = {
          theme: theme.value,
          viewMode: viewMode.value,
          siderCollapsed: siderCollapsed.value,
          videoBitrate: videoBitrate.value,
          precacheVideo: precacheVideo.value,
          videoQuality: videoQuality.value,
          videoVolume: videoVolume.value,
          videoMuted: videoMuted.value,
          videoRate: videoRate.value,
        }
        localStorage.setItem(KEY, JSON.stringify(data))
      } catch {
        /* ignore */
      }
    },
  )

  function cycleTheme(): void {
    theme.value = theme.value === 'auto' ? 'light' : theme.value === 'light' ? 'dark' : 'auto'
  }

  return {
    theme,
    viewMode,
    siderCollapsed,
    videoBitrate,
    precacheVideo,
    videoQuality,
    videoVolume,
    videoMuted,
    videoRate,
    cycleTheme,
  }
})
