<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import {
  NButton,
  NConfigProvider,
  NDropdown,
  NIcon,
  NPopover,
  NSelect,
  NSlider,
  NSpin,
  darkTheme,
  useMessage,
  useThemeVars,
  type SelectOption,
} from 'naive-ui'
import {
  AlbumsOutline,
  ContractOutline,
  ExpandOutline,
  InformationCircleOutline,
  PauseOutline,
  PlayOutline,
  ScanOutline,
  SettingsOutline,
  VolumeHighOutline,
  VolumeLowOutline,
  VolumeMediumOutline,
  VolumeMuteOutline,
} from '@vicons/ionicons5'
import type HlsType from 'hls.js'
import type { CDNCacheNode, Entry, MediaInfo, Quality } from '@/api/types'
import { fsApi, sameOriginAs } from '@/api/fs'
import { mediaApi } from '@/api/media'
import { buildUrl, withToken } from '@/api/http'
import { getToken } from '@/api/token'
import { usePrefsStore } from '@/stores/prefs'
import { baseName } from '@/utils/path'
import { formatBitrate, formatDuration } from '@/utils/format'
import { sleep } from '@/utils/retry'
import { prefetchVideo } from '@/utils/precache'
import { forgetPosition, getResumeTime, savePosition } from '@/utils/playback'

const props = defineProps<{ entry: Entry }>()
const message = useMessage()
const prefs = usePrefsStore()
const vars = useThemeVars()

type Mode = 'direct' | Quality
const RATES = [0.5, 0.75, 1, 1.25, 1.5, 2]

const playerRef = ref<HTMLElement | null>(null)
const videoRef = ref<HTMLVideoElement | null>(null)
const info = ref<MediaInfo | null>(null)
const infoLoading = ref(true)
const mode = ref<Mode>('direct')
const audioTrack = ref(0)
const subtitleIdx = ref(-1)
const error = ref('')
const showInfo = ref(false)
const cdnLoading = ref(false)
let cdnLoaded = false
/** 播放状态文案：准备转码 / 缓冲中 / 正在重试；空串表示正常播放 */
const status = ref('')

const session = ref<string | null>(null)
const hls = shallowRef<HlsType | null>(null)
/** 打开播放器时预取开头用的取消信号 */
const prefetchCtl = new AbortController()
let fallbackTried = false
let cdnFallbackTried = false
let disposed = false
let applySeq = 0
/** 当前直连地址（CDN 签名直链或同源地址），重试时复用 */
let directSrc = ''
/** 是否已经出过画面：出了画面之后就不再按媒体信息自动切画质 */
let started = false
/** 用户手动选过画质/码率/音轨，之后不再自动切换 */
let userPicked = false
/** 直连模式下因网络错误重试的次数 */
let directRetries = 0
/** 播放进度最多每 5 秒写一次 localStorage */
const SAVE_INTERVAL = 5000
let lastSavedAt = 0

// ---------- 播放器 UI 状态 ----------
const playing = ref(false)
const current = ref(0)
const duration = ref(0)
const bufferedRanges = ref<{ left: number; width: number }[]>([])
const volume = ref(1)
const muted = ref(false)
const rate = ref(1)
const controlsVisible = ref(true)
const showSettings = ref(false)
const isFullscreen = ref(false)
const webFullscreen = ref(false)
const hoverTime = ref<number | null>(null)
const dragTime = ref<number | null>(null)
const osd = ref('')
let osdTimer: ReturnType<typeof setTimeout> | undefined
let hideTimer: ReturnType<typeof setTimeout> | undefined
let clickTimer: ReturnType<typeof setTimeout> | undefined
let bodyOverflow = ''

const coarsePointer = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches

const IMAGE_SUBS = new Set(['hdmv_pgs_subtitle', 'pgssub', 'dvd_subtitle', 'dvdsub', 'dvb_subtitle', 'xsub'])

const rateOptions = RATES.map((r) => ({ key: String(r), label: r === 1 ? '正常' : `${r}x` }))
const bitrateOptions: SelectOption[] = [2000, 5000, 10000].map((k) => ({
  value: k,
  label: `${k / 1000} Mbps`,
}))

const volumeIcon = computed(() => {
  if (muted.value || volume.value === 0) return VolumeMuteOutline
  if (volume.value < 0.34) return VolumeLowOutline
  if (volume.value < 0.7) return VolumeMediumOutline
  return VolumeHighOutline
})

const rootVars = computed<Record<string, string>>(() => ({ '--player-accent': vars.value.primaryColor }))

function defaultQuality(m: MediaInfo | null): Quality {
  const h = m?.video?.height ?? 0
  return h > 1000 ? '1080p' : '720p'
}

const qualityOptions = computed<SelectOption[]>(() => {
  const h = info.value?.video?.height ?? 0
  const canTranscode = transcodePlayable
  const opts: SelectOption[] = [
    { label: '原画直连', value: 'direct', disabled: audioTrack.value !== 0 },
    { label: '原画（转码）', value: 'original', disabled: !canTranscode },
    { label: '1080p', value: '1080p', disabled: !canTranscode || (h > 0 && h < 1000) },
    { label: '720p', value: '720p', disabled: !canTranscode || (h > 0 && h < 700) },
    { label: '480p', value: '480p', disabled: !canTranscode },
  ]
  return opts
})

// 浏览器能否解码 HEVC：转码分片经 hls.js（MSE）播放，因此以 MSE 的支持为准。
function browserPlaysHevc(): boolean {
  const w = window as Window & { ManagedMediaSource?: typeof MediaSource }
  const MS = w.ManagedMediaSource ?? window.MediaSource
  try {
    return !!MS?.isTypeSupported?.('video/mp4; codecs="hvc1.1.6.L93.B0"')
  } catch {
    return false
  }
}
const hevcPlayable = browserPlaysHevc()
const transcodePlayable = hevcPlayable

/** 记住的画质；浏览器不能解码转码产物时回落为原画直连 */
function rememberedMode(): Mode {
  const q = prefs.videoQuality
  return q === 'direct' || transcodePlayable ? q : 'direct'
}

const CACHE_STATUS_TEXT: Record<string, string> = {
  HIT: '已缓存',
  STALE: '缓存已过期但仍在用',
  REVALIDATED: '已重新验证',
  UPDATED: '已更新',
  MISS: '未缓存',
  EXPIRED: '缓存已过期',
  DYNAMIC: 'CDN 不缓存',
  BYPASS: '绕过缓存',
  NONE: '未经过 CDN',
}

const cdnCacheSummary = computed(() => {
  const c = info.value?.cdn_cache
  if (!c?.enabled) return '未配置 CDN'
  const nodes = c.nodes ?? []
  if (!nodes.length) return '无法解析 CDN 节点'
  if (c.cached) return `已缓存（${nodes.length} 个节点）`
  const never = nodes.filter((n) => n.status === 'DYNAMIC' || n.status === 'BYPASS' || n.status === 'NONE').length
  if (never === nodes.length) return 'CDN 不缓存该文件'
  if (nodes.some((n) => n.status === 'HIT')) return '部分节点已缓存'
  if (nodes.some((n) => n.error)) return '查询失败'
  return '未缓存'
})

function formatAge(sec: number): string {
  if (sec < 60) return `${sec} 秒`
  if (sec < 3600) return `${Math.floor(sec / 60)} 分钟`
  if (sec < 86400) return `${Math.floor(sec / 3600)} 小时`
  return `${Math.floor(sec / 86400)} 天`
}

function cdnNodeText(n: CDNCacheNode): string {
  if (n.error) return '查询失败：' + n.error
  const text = CACHE_STATUS_TEXT[n.status ?? ''] || n.status || '未知'
  return n.age && n.age > 0 ? `${text} · 已存在 ${formatAge(n.age)}` : text
}

async function loadCdnCache(): Promise<void> {
  if (cdnLoaded || !info.value || !props.entry.cdn_url) return
  cdnLoaded = true
  cdnLoading.value = true
  try {
    const m = await mediaApi.info(props.entry.path, { silent: true, cdn: true })
    if (!disposed) info.value = m
  } catch {
    /* 探测失败不影响播放 */
  } finally {
    cdnLoading.value = false
  }
}

function toggleInfo(): void {
  showInfo.value = !showInfo.value
  if (showInfo.value) void loadCdnCache()
}

const transcoding = computed(() => mode.value !== 'direct' || audioTrack.value !== 0)

const audioOptions = computed<SelectOption[]>(() =>
  (info.value?.audio ?? []).map((a, i) => ({
    value: i,
    label: [a.title || a.language || `音轨 ${i + 1}`, a.codec, a.channels ? `${a.channels}ch` : '']
      .filter(Boolean)
      .join(' · '),
  })),
)

const subtitleOptions = computed<SelectOption[]>(() => [
  { value: -1, label: '无字幕' },
  ...(info.value?.subtitles ?? []).map((s, i) => ({
    value: i,
    disabled: !s.external && IMAGE_SUBS.has((s.codec || '').toLowerCase()),
    label: s.external
      ? `外挂 · ${baseName(s.external)}`
      : [s.title || s.language || `字幕 ${i + 1}`, s.codec].filter(Boolean).join(' · ') +
        (IMAGE_SUBS.has((s.codec || '').toLowerCase()) ? '（图形字幕，不支持）' : ''),
  })),
])

const subtitleSrc = computed(() => {
  const i = subtitleIdx.value
  const s = info.value?.subtitles[i]
  if (i < 0 || !s) return ''
  return s.external ? mediaApi.externalSubtitleUrl(s.external) : mediaApi.embeddedSubtitleUrl(props.entry.path, i)
})
const subtitleLabel = computed(() => {
  const o = subtitleOptions.value.find((x) => x.value === subtitleIdx.value)
  return typeof o?.label === 'string' ? o.label : '字幕'
})

function stopSession(id: string | null): void {
  if (id) void mediaApi.stopHls(id)
}

function destroyHls(): void {
  if (hls.value) {
    hls.value.destroy()
    hls.value = null
  }
}

function resetVideo(): void {
  const v = videoRef.value
  if (!v) return
  v.pause()
  v.removeAttribute('src')
  v.load()
}

function seekWhenReady(v: HTMLVideoElement, t: number): void {
  if (t <= 0) return
  const h = (): void => {
    try {
      v.currentTime = t
    } catch {
      /* ignore */
    }
  }
  v.addEventListener('loadedmetadata', h, { once: true })
}

let sessionRecreates = 0

function directUrl(): string {
  return fsApi.videoUrl(props.entry)
}

async function apply(startAt = 0, recreating = false): Promise<void> {
  if (!recreating) sessionRecreates = 0
  const seq = ++applySeq
  const v = videoRef.value
  if (!v) return
  error.value = ''
  clearStallWatchdog()
  destroyHls()
  const oldSession = session.value
  session.value = null
  stopSession(oldSession)
  resetVideo()
  cdnFallbackTried = false
  directRetries = 0

  if (mode.value === 'direct' && audioTrack.value === 0) {
    directSrc = directUrl()
    status.value = ''
    v.src = directSrc
    seekWhenReady(v, startAt)
    void v.play().catch(() => {})
    return
  }

  status.value = '正在准备转码…'
  try {
    const quality: Quality = mode.value === 'direct' ? 'original' : mode.value
    const r = await mediaApi.transcode({
      path: props.entry.path,
      quality,
      bitrate: prefs.videoBitrate,
      codec: 'h265',
      audio_track: audioTrack.value,
    })
    if (seq !== applySeq || disposed) {
      stopSession(r.id)
      return
    }
    session.value = r.id
    const playlist = r.cdn_playlist && sameOriginAs(r.cdn_playlist) ? r.cdn_playlist : buildUrl(r.playlist)
    const { default: Hls } = await import('hls.js')
    if (seq !== applySeq || disposed) return
    if (Hls.isSupported()) {
      const retryPolicy = (tfbt: number, loadTime: number, retries: number, base: number, max: number) => ({
        default: {
          maxTimeToFirstByteMs: tfbt,
          maxLoadTimeMs: loadTime,
          timeoutRetry: { maxNumRetry: retries, retryDelayMs: base, maxRetryDelayMs: max, backoff: 'exponential' as const },
          errorRetry: { maxNumRetry: retries, retryDelayMs: base, maxRetryDelayMs: max, backoff: 'exponential' as const },
        },
      })
      const inst = new Hls({
        startPosition: startAt > 0 ? startAt : -1,
        enableWorker: true,
        startFragPrefetch: true,
        maxBufferLength: 60,
        maxMaxBufferLength: 600,
        maxBufferSize: 100 * 1000 * 1000,
        backBufferLength: 30,
        capLevelToPlayerSize: true,
        lowLatencyMode: false,
        manifestLoadPolicy: retryPolicy(15000, 30000, 4, 500, 8000),
        playlistLoadPolicy: retryPolicy(15000, 60000, 4, 500, 8000),
        fragLoadPolicy: retryPolicy(20000, 180000, 12, 500, 15000),
        xhrSetup: (xhr) => {
          const t = getToken()
          if (t) xhr.setRequestHeader('Authorization', `Bearer ${t}`)
        },
      })
      let netRetries = 0
      let mediaRecovered = false
      inst.on(Hls.Events.ERROR, (_evt, data) => {
        if (!data.fatal) return
        if (seq !== applySeq) return
        if (data.type === Hls.ErrorTypes.NETWORK_ERROR) {
          const code = data.response?.code
          if ((code === 404 || code === 410) && sessionRecreates < 2) {
            sessionRecreates++
            status.value = '转码会话已失效，正在重新准备…'
            void sleep(400 * sessionRecreates).then(() => {
              if (seq === applySeq && !disposed) void apply(v.currentTime || startAt, true)
            })
            return
          }
          if (netRetries < 6) {
            netRetries++
            const delay = Math.min(8000, 500 * 2 ** (netRetries - 1))
            status.value = `网络不稳定，正在重试（${netRetries}/6）…`
            void sleep(delay).then(() => {
              if (seq !== applySeq || disposed) return
              status.value = '缓冲中…'
              inst.startLoad()
            })
            return
          }
        }
        if (data.type === Hls.ErrorTypes.MEDIA_ERROR && !mediaRecovered) {
          mediaRecovered = true
          inst.recoverMediaError()
          return
        }
        status.value = ''
        error.value = `播放失败：${data.details}`
        destroyHls()
      })
      inst.on(Hls.Events.MANIFEST_PARSED, () => {
        if (seq !== applySeq) return
        status.value = '缓冲中…'
        void v.play().catch(() => {})
      })
      seekWhenReady(v, startAt)
      inst.loadSource(playlist)
      inst.attachMedia(v)
      hls.value = inst
    } else if (v.canPlayType('application/vnd.apple.mpegurl')) {
      v.src = withToken(playlist)
      seekWhenReady(v, startAt)
      void v.play().catch(() => {})
    } else {
      status.value = ''
      error.value = '当前浏览器不支持 HLS 播放'
    }
  } catch {
    if (seq === applySeq) {
      status.value = ''
      error.value = '创建转码会话失败，请重试'
    }
  }
}

function currentTime(): number {
  return videoRef.value?.currentTime ?? 0
}

// ---------- 播放进度记忆 ----------
function savePlayback(force = false): void {
  const v = videoRef.value
  if (!v || !v.currentSrc || v.readyState === 0) return
  const now = Date.now()
  if (!force && now - lastSavedAt < SAVE_INTERVAL) return
  lastSavedAt = now
  const dur = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : (info.value?.duration ?? 0)
  savePosition(props.entry, v.currentTime, dur)
}

function onTimeUpdate(): void {
  const v = videoRef.value
  if (!v) return
  current.value = v.currentTime
  duration.value = Number.isFinite(v.duration) ? v.duration : duration.value
  updateBuffered()
  clearStallWatchdog()
  savePlayback()
}

function updateBuffered(): void {
  const v = videoRef.value
  const dur = Number.isFinite(v?.duration) && v && v.duration > 0 ? v.duration : duration.value
  if (!v || !dur) {
    bufferedRanges.value = []
    return
  }
  const ranges: { left: number; width: number }[] = []
  for (let i = 0; i < v.buffered.length; i++) {
    const start = v.buffered.start(i)
    const end = v.buffered.end(i)
    ranges.push({ left: (start / dur) * 100, width: Math.max(0, ((end - start) / dur) * 100) })
  }
  bufferedRanges.value = ranges
}

function onDurationChange(): void {
  const v = videoRef.value
  if (!v) return
  if (Number.isFinite(v.duration) && v.duration > 0) duration.value = v.duration
  updateBuffered()
}

function onEnded(): void {
  forgetPosition(props.entry)
  clearStallWatchdog()
  status.value = ''
  playing.value = false
  controlsVisible.value = true
}

function onModeChange(v: Mode): void {
  userPicked = true
  mode.value = v
  prefs.videoQuality = v
  void apply(currentTime())
}

function onBitrateChange(k: number): void {
  userPicked = true
  prefs.videoBitrate = k
  if (transcoding.value) void apply(currentTime())
}

function onAudioChange(i: number): void {
  userPicked = true
  audioTrack.value = i
  if (i !== 0 && mode.value === 'direct') mode.value = defaultQuality(info.value)
  void apply(currentTime())
}

async function retryDirect(): Promise<void> {
  if (directRetries >= 3) return
  directRetries++
  const seq = applySeq
  status.value = `网络中断，正在重试（${directRetries}/3）…`
  const t = currentTime()
  await sleep(Math.min(8000, 800 * 2 ** (directRetries - 1)))
  if (disposed || seq !== applySeq) return
  const v = videoRef.value
  if (!v) return
  v.removeAttribute('src')
  v.load()
  v.src = directSrc || directUrl()
  seekWhenReady(v, t)
  status.value = '缓冲中…'
  void v.play().catch(() => {})
}

function onVideoError(): void {
  const v = videoRef.value
  const err = v?.error
  if (!v || !err) return
  if (mode.value !== 'direct' || hls.value) return
  if (err.code === err.MEDIA_ERR_NETWORK) {
    if (directRetries < 3) {
      status.value = ''
      void retryDirect()
      return
    }
    if (props.entry.cdn_url && sameOriginAs(props.entry.cdn_url) && !cdnFallbackTried) {
      cdnFallbackTried = true
      directSrc = fsApi.rawUrl(props.entry.path)
      const t = currentTime()
      v.src = directSrc
      seekWhenReady(v, t)
      void v.play().catch(() => {})
      return
    }
  }
  if (!fallbackTried && transcodePlayable) {
    fallbackTried = true
    message.info('浏览器无法直接播放该视频，已切换为转码播放')
    mode.value = defaultQuality(info.value)
    void apply(v.currentTime)
  } else {
    status.value = ''
    error.value = transcodePlayable ? '视频无法播放' : '浏览器无法播放该视频（转码仅输出 H.265）'
  }
}

const STALL_TIMEOUT = 12000
let stallTimer: ReturnType<typeof setTimeout> | undefined

function clearStallWatchdog(): void {
  if (stallTimer) {
    clearTimeout(stallTimer)
    stallTimer = undefined
  }
}

function armStallWatchdog(): void {
  if (stallTimer) return
  stallTimer = setTimeout(() => {
    stallTimer = undefined
    const v = videoRef.value
    if (!v || disposed || v.readyState >= 3) return
    if (v.paused) return
    if (hls.value) {
      status.value = '缓冲中断，正在重试…'
      hls.value.startLoad()
      return
    }
    status.value = ''
    void retryDirect()
  }, STALL_TIMEOUT)
}

function onWaiting(): void {
  if (!status.value) status.value = '缓冲中…'
  armStallWatchdog()
}

function onPlaying(): void {
  started = true
  directRetries = 0
  status.value = ''
  playing.value = true
  clearStallWatchdog()
  applyRate()
  scheduleHide()
}

function retryPlayback(): void {
  error.value = ''
  fallbackTried = false
  cdnFallbackTried = false
  sessionRecreates = 0
  void apply(currentTime())
}

function onTrackLoad(): void {
  const v = videoRef.value
  if (!v) return
  for (const t of Array.from(v.textTracks)) t.mode = 'showing'
}

// ---------- 播放控制 ----------
function flash(text: string): void {
  osd.value = text
  if (osdTimer) clearTimeout(osdTimer)
  osdTimer = setTimeout(() => {
    osd.value = ''
    osdTimer = undefined
  }, 900)
}

function showControls(): void {
  controlsVisible.value = true
  scheduleHide()
}

function scheduleHide(): void {
  if (hideTimer) {
    clearTimeout(hideTimer)
    hideTimer = undefined
  }
  if (!playing.value || error.value || showSettings.value) {
    controlsVisible.value = true
    return
  }
  hideTimer = setTimeout(() => {
    if (playing.value && !error.value && !showSettings.value) controlsVisible.value = false
  }, 3000)
}

function togglePlay(): void {
  const v = videoRef.value
  if (!v) return
  if (v.paused) void v.play().catch(() => {})
  else v.pause()
  showControls()
}

function seekTo(t: number): void {
  const v = videoRef.value
  if (!v) return
  const max = Number.isFinite(v.duration) && v.duration > 0 ? v.duration : duration.value
  const target = Math.min(Math.max(t, 0), max || t)
  try {
    v.currentTime = target
  } catch {
    /* ignore */
  }
  current.value = target
  showControls()
}

function seekBy(delta: number): void {
  seekTo(currentTime() + delta)
  flash(`${delta > 0 ? '+' : ''}${delta} 秒`)
}

function applyRate(): void {
  const v = videoRef.value
  if (v) v.playbackRate = rate.value
}

function setRate(value: number): void {
  rate.value = value
  prefs.videoRate = value
  applyRate()
  flash(`倍速 ${value}x`)
}

function setVolumeValue(value: number): void {
  const v = videoRef.value
  const next = Math.min(Math.max(value, 0), 1)
  volume.value = next
  muted.value = false
  if (v) {
    v.volume = next
    v.muted = false
  }
  prefs.videoVolume = next
  prefs.videoMuted = false
  flash(next === 0 ? '静音' : `音量 ${Math.round(next * 100)}%`)
}

function toggleMute(): void {
  const v = videoRef.value
  const next = !muted.value
  muted.value = next
  if (v) v.muted = next
  prefs.videoMuted = next
  flash(next ? '静音' : '取消静音')
}

function volumeUp(): void {
  if (muted.value) setVolumeValue(Math.max(volume.value, 0.1))
  else setVolumeValue(volume.value + 0.1)
}

function volumeDown(): void {
  if (muted.value) setVolumeValue(Math.max(volume.value - 0.1, 0))
  else setVolumeValue(volume.value - 0.1)
}

function onVolumeChange(): void {
  const v = videoRef.value
  if (!v) return
  volume.value = v.volume
  muted.value = v.muted
}

function onRateChange(): void {
  const v = videoRef.value
  if (v) rate.value = v.playbackRate
}

function onLoadedMetadata(): void {
  const v = videoRef.value
  if (!v) return
  duration.value = Number.isFinite(v.duration) ? v.duration : duration.value
  v.volume = prefs.videoVolume
  v.muted = prefs.videoMuted
  applyRate()
  updateBuffered()
}

// ---------- 进度条 ----------
function percentOf(t: number): number {
  return duration.value > 0 ? Math.min(100, Math.max(0, (t / duration.value) * 100)) : 0
}
const playedPercent = computed(() => percentOf(dragTime.value ?? current.value))
const hoverPercent = computed(() => (hoverTime.value === null ? 0 : percentOf(hoverTime.value)))
const tooltipTime = computed(() => dragTime.value ?? hoverTime.value ?? 0)

function timeAtEvent(e: PointerEvent): number {
  const el = e.currentTarget as HTMLElement | null
  if (!el || !duration.value) return 0
  const rect = el.getBoundingClientRect()
  const ratio = Math.min(1, Math.max(0, (e.clientX - rect.left) / rect.width))
  return ratio * duration.value
}

function onProgressDown(e: PointerEvent): void {
  if (!duration.value) return
  const el = e.currentTarget as HTMLElement
  el.setPointerCapture(e.pointerId)
  dragTime.value = timeAtEvent(e)
  hoverTime.value = dragTime.value
  showControls()
}

function onProgressMove(e: PointerEvent): void {
  const t = timeAtEvent(e)
  hoverTime.value = t
  if (dragTime.value !== null) dragTime.value = t
}

function onProgressUp(e: PointerEvent): void {
  if (dragTime.value === null) return
  const t = dragTime.value
  dragTime.value = null
  seekTo(t)
  ;(e.currentTarget as HTMLElement).releasePointerCapture(e.pointerId)
}

function onProgressLeave(): void {
  if (dragTime.value === null) hoverTime.value = null
}

// ---------- 全屏 / 网页全屏 ----------
type LockableOrientation = ScreenOrientation & { lock?: (o: 'landscape') => Promise<void> }

function fullscreenElement(): Element | null {
  const d = document as Document & { webkitFullscreenElement?: Element | null }
  return document.fullscreenElement ?? d.webkitFullscreenElement ?? null
}

function isLandscapeVideo(v: HTMLVideoElement): boolean {
  const w = v.videoWidth || info.value?.video?.width || 0
  const h = v.videoHeight || info.value?.video?.height || 0
  return !w || !h || w >= h
}

let orientationLocked = false

function unlockOrientation(): void {
  if (!orientationLocked) return
  orientationLocked = false
  try {
    screen.orientation?.unlock()
  } catch {
    /* ignore */
  }
}

async function onFullscreenChange(): Promise<void> {
  isFullscreen.value = !!fullscreenElement()
  const v = videoRef.value
  const el = fullscreenElement()
  if (!v || !el || !(el === v || el.contains(v))) {
    unlockOrientation()
    return
  }
  showControls()
  const o = screen.orientation as LockableOrientation | undefined
  if (!coarsePointer || !o?.lock || !isLandscapeVideo(v)) return
  try {
    await o.lock('landscape')
    orientationLocked = true
  } catch {
    /* 浏览器不支持或不允许锁定方向 */
  }
}

async function toggleFullscreen(): Promise<void> {
  const el = playerRef.value
  if (!el) return
  if (fullscreenElement()) {
    try {
      await document.exitFullscreen()
    } catch {
      /* ignore */
    }
    return
  }
  try {
    if (el.requestFullscreen) await el.requestFullscreen()
    else {
      const v = videoRef.value as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null
      v?.webkitEnterFullscreen?.()
    }
  } catch {
    const v = videoRef.value as (HTMLVideoElement & { webkitEnterFullscreen?: () => void }) | null
    v?.webkitEnterFullscreen?.()
  }
}

function setBodyScrollLock(locked: boolean): void {
  if (locked) {
    bodyOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
  } else {
    document.body.style.overflow = bodyOverflow
  }
}

function toggleWebFullscreen(): void {
  webFullscreen.value = !webFullscreen.value
  setBodyScrollLock(webFullscreen.value)
  showControls()
}

function exitWebFullscreen(): void {
  if (!webFullscreen.value) return
  webFullscreen.value = false
  setBodyScrollLock(false)
}

async function togglePip(): Promise<void> {
  const v = videoRef.value
  if (!v) return
  try {
    if (document.pictureInPictureElement) await document.exitPictureInPicture()
    else await v.requestPictureInPicture()
  } catch {
    /* 浏览器不允许画中画 */
  }
}

// ---------- 点击 / 键盘 ----------
function onStageClick(): void {
  if (coarsePointer) {
    showControls()
    return
  }
  if (clickTimer) return
  clickTimer = setTimeout(() => {
    clickTimer = undefined
    togglePlay()
  }, 220)
}

function onStageDblClick(): void {
  if (clickTimer) {
    clearTimeout(clickTimer)
    clickTimer = undefined
  }
  void toggleFullscreen()
}

function isEditableTarget(t: EventTarget | null): boolean {
  const el = t as HTMLElement | null
  if (!el) return false
  const tag = el.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || el.isContentEditable) return true
  return !!el.closest('.n-base-selection, .n-select, .n-popover')
}

function onKeydown(e: KeyboardEvent): void {
  if (isEditableTarget(e.target)) return
  if (document.querySelector('.n-dialog, .n-modal-mask')) return
  const key = e.key
  if (showSettings.value && (key === ' ' || key.startsWith('Arrow'))) return
  if (key === ' ' || key.toLowerCase() === 'k') {
    e.preventDefault()
    togglePlay()
  } else if (key === 'ArrowLeft') {
    e.preventDefault()
    seekBy(e.shiftKey ? -10 : -5)
  } else if (key === 'ArrowRight') {
    e.preventDefault()
    seekBy(e.shiftKey ? 10 : 5)
  } else if (key === 'ArrowUp') {
    e.preventDefault()
    volumeUp()
  } else if (key === 'ArrowDown') {
    e.preventDefault()
    volumeDown()
  } else if (key.toLowerCase() === 'm') {
    e.preventDefault()
    toggleMute()
  } else if (key.toLowerCase() === 'f') {
    e.preventDefault()
    if (webFullscreen.value) exitWebFullscreen()
    void toggleFullscreen()
  } else if (key === 'Escape') {
    if (webFullscreen.value) {
      e.preventDefault()
      exitWebFullscreen()
    }
  }
}

let keyboardListening = false
function listenKeys(): void {
  if (keyboardListening) return
  window.addEventListener('keydown', onKeydown)
  keyboardListening = true
}
function unlistenKeys(): void {
  if (!keyboardListening) return
  window.removeEventListener('keydown', onKeydown)
  keyboardListening = false
}

// 页面关闭时尽量停止转码会话
function onPageHide(): void {
  savePlayback(true)
  const id = session.value
  if (!id) return
  const t = getToken()
  void fetch(buildUrl(`/media/hls/${encodeURIComponent(id)}`), {
    method: 'DELETE',
    keepalive: true,
    headers: t ? { Authorization: `Bearer ${t}` } : {},
  }).catch(() => {})
}

watch([playing, error, showSettings], scheduleHide)

onMounted(() => {
  const v = videoRef.value
  if (v) {
    v.volume = prefs.videoVolume
    v.muted = prefs.videoMuted
    volume.value = prefs.videoVolume
    muted.value = prefs.videoMuted
    rate.value = prefs.videoRate
  }
  window.addEventListener('pagehide', onPageHide)
  document.addEventListener('fullscreenchange', onFullscreenChange)
  document.addEventListener('webkitfullscreenchange', onFullscreenChange)
  listenKeys()
  if (prefs.precacheVideo) prefetchVideo(props.entry, prefetchCtl.signal)
  mode.value = rememberedMode()
  directSrc = directUrl()
  const resume = getResumeTime(props.entry)
  void apply(resume)
  if (resume > 0) message.info(`已从上次的 ${formatDuration(resume)} 继续播放`, { duration: 2500 })
  void (async () => {
    try {
      const m = await mediaApi.info(props.entry.path, { silent: true })
      if (disposed) return
      info.value = m
      if (!userPicked && !started && !m.direct_play && transcodePlayable && mode.value === 'direct') {
        mode.value = defaultQuality(m)
        void apply(videoRef.value?.currentTime ?? 0)
      }
    } catch {
      if (!disposed) info.value = null
    } finally {
      if (!disposed) infoLoading.value = false
    }
  })()
})

onActivated(() => {
  listenKeys()
})

onDeactivated(() => {
  videoRef.value?.pause()
  savePlayback(true)
  exitWebFullscreen()
  unlistenKeys()
})

onBeforeUnmount(() => {
  savePlayback(true)
  disposed = true
  applySeq++
  prefetchCtl.abort()
  clearStallWatchdog()
  if (hideTimer) clearTimeout(hideTimer)
  if (osdTimer) clearTimeout(osdTimer)
  if (clickTimer) clearTimeout(clickTimer)
  if (webFullscreen.value) setBodyScrollLock(false)
  unlistenKeys()
  window.removeEventListener('pagehide', onPageHide)
  document.removeEventListener('fullscreenchange', onFullscreenChange)
  document.removeEventListener('webkitfullscreenchange', onFullscreenChange)
  unlockOrientation()
  destroyHls()
  stopSession(session.value)
  session.value = null
  resetVideo()
})
</script>

<template>
  <div
    ref="playerRef"
    class="player"
    :class="{ 'is-web-full': webFullscreen, 'controls-hidden': !controlsVisible }"
    :style="rootVars"
    @pointermove="showControls"
  >
    <n-config-provider :theme="darkTheme" abstract>
      <div class="stage" @click="onStageClick" @dblclick="onStageDblClick">
        <video
          ref="videoRef"
          class="video"
          playsinline
          preload="auto"
          :poster="mediaApi.thumbUrl(entry, 1024) || undefined"
          @loadedmetadata="onLoadedMetadata"
          @durationchange="onDurationChange"
          @error="onVideoError"
          @waiting="onWaiting"
          @stalled="onWaiting"
          @playing="onPlaying"
          @pause="playing = false"
          @play="playing = true"
          @ended="onEnded"
          @progress="updateBuffered(); clearStallWatchdog()"
          @timeupdate="onTimeUpdate"
          @volumechange="onVolumeChange"
          @ratechange="onRateChange"
        >
          <track
            v-if="subtitleSrc"
            :key="subtitleSrc"
            kind="subtitles"
            :src="subtitleSrc"
            :label="subtitleLabel"
            srclang="und"
            default
            @load="onTrackLoad"
          />
        </video>

        <button v-if="!playing && !error" class="center-play" type="button" aria-label="播放" @click.stop="togglePlay">
          <n-icon :size="46"><PlayOutline /></n-icon>
        </button>

        <transition name="fade">
          <div v-if="status" class="status-chip"><n-spin :size="14" /><span>{{ status }}</span></div>
        </transition>

        <transition name="fade">
          <div v-if="osd" class="osd">{{ osd }}</div>
        </transition>

        <transition name="fade">
          <div v-if="info && showInfo" class="info-float" @click.stop>
            <div><span>容器</span>{{ info.format || '-' }}</div>
            <div><span>时长</span>{{ formatDuration(info.duration) }}</div>
            <div><span>码率</span>{{ formatBitrate(info.bit_rate) }}</div>
            <div v-if="info.video">
              <span>视频</span>{{ info.video.codec }} · {{ info.video.width }}×{{ info.video.height }}
              <template v-if="info.video.fps"> · {{ Math.round(info.video.fps * 100) / 100 }} fps</template>
            </div>
            <div v-for="(a, i) in info.audio" :key="'a' + i">
              <span>音轨 {{ i + 1 }}</span>{{ a.codec }}<template v-if="a.channels"> · {{ a.channels }} 声道</template>
              <template v-if="a.language"> · {{ a.language }}</template><template v-if="a.title"> · {{ a.title }}</template>
            </div>
            <div v-if="info.subtitles.length"><span>字幕</span>{{ info.subtitles.length }} 条</div>
            <div><span>直连</span>{{ info.direct_play ? '浏览器可直接播放' : '需要转码' }}</div>
            <div v-if="cdnLoading"><span>缓存状态</span>查询中…</div>
            <div v-else-if="info.cdn_cache?.enabled"><span>缓存状态</span>{{ cdnCacheSummary }}</div>
            <template v-if="info.cdn_cache?.enabled">
              <div v-for="n in info.cdn_cache.nodes" :key="'cdn-' + n.address" class="cdn-node">
                <span>{{ n.colo || n.address }}</span>{{ cdnNodeText(n) }}
              </div>
            </template>
          </div>
        </transition>

        <div v-if="showInfo && infoLoading && !info" class="info-float" @click.stop>读取媒体信息…</div>

        <div v-if="webFullscreen" class="web-full-title" @click.stop>{{ entry.name }}</div>
      </div>

      <div v-if="error" class="error-panel" @click.stop>
        <div class="error-text">{{ error }}</div>
        <n-button size="small" type="primary" @click="retryPlayback">重试</n-button>
      </div>

      <div class="controls" :class="{ 'is-visible': controlsVisible }" @click.stop @pointerdown.stop>
        <div class="row">
          <button class="ctl" type="button" :aria-label="playing ? '暂停' : '播放'" @click="togglePlay">
            <n-icon :size="22"><component :is="playing ? PauseOutline : PlayOutline" /></n-icon>
          </button>
          <span class="time">{{ formatDuration(dragTime ?? current) }} <span class="sep">/</span> {{ formatDuration(duration) }}</span>

          <div class="spacer" />

          <div class="volume-group">
            <button class="ctl" type="button" :aria-label="muted ? '取消静音' : '静音'" @click="toggleMute">
              <n-icon :size="20"><component :is="volumeIcon" /></n-icon>
            </button>
            <n-popover trigger="hover" placement="top" :show-arrow="false" :disabled="coarsePointer">
              <template #trigger><span class="volume-hit" /></template>
              <div class="volume-slider">
                <n-slider :value="Math.round(volume * 100)" :min="0" :max="100" :step="5" :tooltip="false" @update:value="setVolumeValue($event / 100)" />
              </div>
            </n-popover>
          </div>

          <n-dropdown trigger="click" placement="top-end" :options="rateOptions" @select="setRate(Number($event))">
            <button class="ctl-text" type="button" aria-label="倍速">{{ rate === 1 ? '倍速' : `${rate}x` }}</button>
          </n-dropdown>

          <n-popover v-model:show="showSettings" trigger="click" placement="top-end" style="width: 280px">
            <template #trigger>
              <button class="ctl" type="button" aria-label="播放设置">
                <n-icon :size="20"><SettingsOutline /></n-icon>
              </button>
            </template>
            <div class="settings" @click.stop>
              <label class="set-row">
                <span>画质</span>
                <n-select size="small" :value="mode" :options="qualityOptions" :consistent-menu-width="false" @update:value="onModeChange" />
              </label>
              <label v-if="transcoding" class="set-row">
                <span>码率</span>
                <n-select size="small" :value="prefs.videoBitrate" :options="bitrateOptions" :consistent-menu-width="false" @update:value="onBitrateChange" />
              </label>
              <label v-if="transcodePlayable && audioOptions.length > 1" class="set-row">
                <span>音轨</span>
                <n-select size="small" :value="audioTrack" :options="audioOptions" :consistent-menu-width="false" @update:value="onAudioChange" />
              </label>
              <label v-if="subtitleOptions.length > 1" class="set-row">
                <span>字幕</span>
                <n-select v-model:value="subtitleIdx" size="small" :options="subtitleOptions" :consistent-menu-width="false" />
              </label>
              <button class="info-toggle" type="button" :class="{ on: showInfo }" @click="toggleInfo">
                <n-icon :component="InformationCircleOutline" /> 媒体信息
              </button>
            </div>
          </n-popover>

          <button class="ctl" type="button" aria-label="画中画" @click="togglePip">
            <n-icon :size="20"><AlbumsOutline /></n-icon>
          </button>
          <button v-if="!coarsePointer" class="ctl" type="button" aria-label="网页全屏" @click="toggleWebFullscreen">
            <n-icon :size="20"><ScanOutline /></n-icon>
          </button>
          <button class="ctl" type="button" aria-label="全屏" @click="toggleFullscreen">
            <n-icon :size="20"><component :is="isFullscreen ? ContractOutline : ExpandOutline" /></n-icon>
          </button>
        </div>

        <div
          class="progress"
          role="slider"
          aria-label="播放进度"
          :aria-valuemin="0"
          :aria-valuemax="Math.round(duration)"
          :aria-valuenow="Math.round(dragTime ?? current)"
          @pointerdown="onProgressDown"
          @pointermove="onProgressMove"
          @pointerup="onProgressUp"
          @pointercancel="onProgressUp"
          @pointerleave="onProgressLeave"
        >
          <div class="track">
            <div v-for="(r, i) in bufferedRanges" :key="i" class="buffered" :style="{ left: r.left + '%', width: r.width + '%' }" />
            <div class="played" :style="{ width: playedPercent + '%' }" />
          </div>
          <div class="thumb" :style="{ left: playedPercent + '%' }" />
          <div v-if="(hoverTime !== null || dragTime !== null) && duration" class="tip" :style="{ left: hoverPercent + '%' }">
            {{ formatDuration(tooltipTime) }}
          </div>
        </div>
      </div>
    </n-config-provider>
  </div>
</template>

<style scoped>
.player {
  position: relative;
  width: 100%;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  border-radius: 8px;
  background: #000;
  color: #fff;
  color-scheme: dark;
}
.player.is-web-full {
  position: fixed;
  inset: 0;
  z-index: 1800;
  border-radius: 0;
}
.player:fullscreen {
  border-radius: 0;
}
.player.controls-hidden {
  cursor: none;
}
.stage {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
}
.video {
  width: 100%;
  height: 100%;
  object-fit: contain;
  background: #000;
  outline: none;
}
.center-play {
  position: absolute;
  display: grid;
  width: 72px;
  height: 72px;
  place-items: center;
  padding: 0;
  border: 1px solid rgba(255, 255, 255, 0.28);
  border-radius: 50%;
  background: rgba(0, 0, 0, 0.35);
  color: #fff;
  cursor: pointer;
  backdrop-filter: blur(6px);
}
.center-play:hover {
  background: color-mix(in srgb, var(--player-accent) 70%, transparent);
  border-color: transparent;
}
.status-chip {
  position: absolute;
  top: 12px;
  left: 50%;
  z-index: 1;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 12px;
  border: 1px solid rgba(255, 255, 255, 0.1);
  border-radius: 999px;
  background: rgba(12, 12, 14, 0.55);
  color: rgba(255, 255, 255, 0.9);
  font-size: 12.5px;
  line-height: 1.5;
  white-space: nowrap;
  transform: translateX(-50%);
  pointer-events: none;
  backdrop-filter: blur(8px);
}
.osd {
  position: absolute;
  top: 50%;
  left: 50%;
  z-index: 2;
  padding: 6px 16px;
  border-radius: 8px;
  background: rgba(0, 0, 0, 0.6);
  color: #fff;
  font-size: 14px;
  transform: translate(-50%, -50%);
  pointer-events: none;
}
.error-panel {
  position: absolute;
  top: 50%;
  left: 50%;
  z-index: 3;
  display: flex;
  max-width: min(420px, calc(100% - 32px));
  flex-direction: column;
  gap: 12px;
  align-items: center;
  padding: 16px 20px;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 10px;
  background: rgba(12, 12, 14, 0.72);
  text-align: center;
  transform: translate(-50%, -50%);
  backdrop-filter: blur(10px);
}
.error-text {
  font-size: 13.5px;
  line-height: 1.6;
}
.info-float {
  position: absolute;
  top: 12px;
  left: 12px;
  z-index: 2;
  max-width: min(380px, calc(100% - 24px));
  max-height: calc(100% - 96px);
  overflow-y: auto;
  padding: 10px 12px;
  border: 1px solid rgba(255, 255, 255, 0.12);
  border-radius: 8px;
  background: rgba(12, 12, 14, 0.58);
  color: rgba(255, 255, 255, 0.9);
  font-size: 12.5px;
  line-height: 1.6;
  backdrop-filter: blur(10px);
}
.info-float > div + div {
  margin-top: 2px;
}
.info-float span {
  display: inline-block;
  min-width: 52px;
  margin-right: 8px;
  opacity: 0.6;
}
.info-float .cdn-node {
  padding-left: 12px;
  opacity: 0.85;
}
.info-float .cdn-node span {
  min-width: 40px;
}
.web-full-title {
  position: absolute;
  top: 14px;
  right: 18px;
  z-index: 2;
  max-width: 50%;
  overflow: hidden;
  font-size: 13px;
  text-overflow: ellipsis;
  white-space: nowrap;
  opacity: 0.8;
  pointer-events: none;
}
.controls {
  position: absolute;
  right: 0;
  bottom: 0;
  left: 0;
  z-index: 2;
  padding: 26px 14px 10px;
  background: linear-gradient(to top, rgba(0, 0, 0, 0.78), rgba(0, 0, 0, 0));
  opacity: 0;
  transition: opacity 0.18s ease;
  pointer-events: none;
}
.controls.is-visible {
  opacity: 1;
  pointer-events: auto;
}
.row {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 34px;
}
.ctl {
  display: grid;
  flex: none;
  width: 34px;
  height: 32px;
  place-items: center;
  padding: 0;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: #fff;
  cursor: pointer;
}
.ctl:hover,
.ctl:focus-visible {
  background: rgba(255, 255, 255, 0.14);
  outline: none;
}
.ctl-text {
  flex: none;
  min-width: 44px;
  height: 32px;
  padding: 0 6px;
  border: 0;
  border-radius: 6px;
  background: transparent;
  color: #fff;
  font-size: 12.5px;
  cursor: pointer;
}
.ctl-text:hover,
.ctl-text:focus-visible {
  background: rgba(255, 255, 255, 0.14);
  outline: none;
}
.time {
  flex: none;
  margin-left: 2px;
  font-size: 12.5px;
  font-variant-numeric: tabular-nums;
  opacity: 0.85;
  white-space: nowrap;
}
.sep {
  opacity: 0.45;
  margin: 0 2px;
}
.spacer {
  flex: 1;
}
.volume-group {
  position: relative;
  display: flex;
  align-items: center;
}
.volume-hit {
  position: absolute;
  inset: -8px -6px;
}
.volume-slider {
  width: 110px;
  padding: 4px 8px;
}
.progress {
  position: relative;
  height: 14px;
  margin-top: 4px;
  cursor: pointer;
  touch-action: none;
}
.track {
  position: absolute;
  top: 5px;
  right: 0;
  left: 0;
  height: 4px;
  overflow: hidden;
  border-radius: 2px;
  background: rgba(255, 255, 255, 0.24);
}
.buffered {
  position: absolute;
  top: 0;
  bottom: 0;
  background: rgba(255, 255, 255, 0.34);
}
.played {
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  background: var(--player-accent);
}
.thumb {
  position: absolute;
  top: 7px;
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: #fff;
  box-shadow: 0 0 0 2px color-mix(in srgb, var(--player-accent) 70%, transparent);
  transform: translateX(-50%);
  opacity: 0;
  transition: opacity 0.12s ease;
}
.progress:hover .thumb,
.progress:focus-visible .thumb {
  opacity: 1;
}
.tip {
  position: absolute;
  bottom: 18px;
  padding: 2px 6px;
  border-radius: 4px;
  background: rgba(0, 0, 0, 0.75);
  font-size: 11.5px;
  font-variant-numeric: tabular-nums;
  transform: translateX(-50%);
  pointer-events: none;
  white-space: nowrap;
}
.settings {
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.set-row {
  display: grid;
  grid-template-columns: 44px 1fr;
  gap: 8px;
  align-items: center;
  font-size: 13px;
}
.set-row > span {
  opacity: 0.7;
}
.info-toggle {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  align-self: flex-start;
  padding: 4px 0;
  border: 0;
  background: transparent;
  color: inherit;
  font-size: 13px;
  cursor: pointer;
  opacity: 0.8;
}
.info-toggle:hover,
.info-toggle.on {
  opacity: 1;
}
.info-toggle.on {
  color: #63e2b7;
}
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.15s;
}
.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
@media (max-width: 768px) {
  .controls {
    padding: 18px 8px 6px;
  }
  .ctl {
    width: 32px;
  }
  .center-play {
    width: 58px;
    height: 58px;
  }
}
</style>
