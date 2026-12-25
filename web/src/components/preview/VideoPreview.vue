<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { NAlert, NButton, NIcon, NSelect, NSpin, useMessage, type SelectOption } from 'naive-ui'
import { InformationCircleOutline } from '@vicons/ionicons5'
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

type Mode = 'direct' | Quality

const videoRef = ref<HTMLVideoElement | null>(null)
const info = ref<MediaInfo | null>(null)
const infoLoading = ref(true)
const mode = ref<Mode>('direct')
const audioTrack = ref(0)
const subtitleIdx = ref(-1)
const error = ref('')
const showInfo = ref(false)
/** CDN 缓存状态是「按需探测」的：打开媒体信息面板时才去查 */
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

const IMAGE_SUBS = new Set(['hdmv_pgs_subtitle', 'pgssub', 'dvd_subtitle', 'dvdsub', 'dvb_subtitle', 'xsub'])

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

// 转码码率（kbps）：只保留这三档，与服务端一致（每档对应一份独立缓存）
const BITRATES = [2000, 5000, 10000]
const bitrateOptions: SelectOption[] = BITRATES.map((k) => ({
  value: k,
  label: `${k / 1000} Mbps`,
}))

// 浏览器能否解码 HEVC：转码分片经 hls.js（MSE）播放，因此以 MSE 的支持为准。
// 只走原生 HLS 的浏览器（如 iOS 早期版本）不支持 MPEG-TS 中的 HEVC。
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

/**
 * 转码只输出 HEVC（服务端亦如此），因此浏览器无法解码 HEVC 时不能播放转码版本：
 * 画质下拉里的转码档会被禁用，只保留原画直连。
 */
const transcodePlayable = hevcPlayable

/** 记住的画质；浏览器不能解码转码产物时回落为原画直连 */
function rememberedMode(): Mode {
  const q = prefs.videoQuality
  return q === 'direct' || transcodePlayable ? q : 'direct'
}

/** Cloudflare 响应头的 cf-cache-status 文案 */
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

/** 汇总文案：全部命中 / 部分命中 / 未缓存 / 未经过 CDN */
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

function cdnNodeText(n: CDNCacheNode): string {
  if (n.error) return '查询失败：' + n.error
  const text = CACHE_STATUS_TEXT[n.status ?? ''] || n.status || '未知'
  return n.age && n.age > 0 ? `${text} · 已存在 ${formatAge(n.age)}` : text
}

function formatAge(sec: number): string {
  if (sec < 60) return `${sec} 秒`
  if (sec < 3600) return `${Math.floor(sec / 60)} 分钟`
  if (sec < 86400) return `${Math.floor(sec / 3600)} 小时`
  return `${Math.floor(sec / 86400)} 天`
}

/** 打开媒体信息面板时才探测 CDN 缓存状态（很慢，不能放在播放路径上） */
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
  const h = () => {
    try {
      v.currentTime = t
    } catch {
      /* ignore */
    }
  }
  v.addEventListener('loadedmetadata', h, { once: true })
}

// 转码会话可能因缓存淘汰或服务重启而失效（404），此时自动重建
let sessionRecreates = 0

/** 当前直连地址：配置了 CDN 时优先用固定签名直链（URL 不变、允许公开缓存） */
function directUrl(): string {
  // 服务端对视频返回可缓存响应头，配合 URL 里的内容版本，浏览器可以长期缓存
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
    // 页面就在 CDN 域名下时走永久签名的播放列表（分片自带签名、边缘可缓存）；
    // 局域网/其它入口仍用同源地址——经公网绕一圈每个分片要多等好几秒。
    const playlist = r.cdn_playlist && sameOriginAs(r.cdn_playlist) ? r.cdn_playlist : buildUrl(r.playlist)
    const { default: Hls } = await import('hls.js')
    if (seq !== applySeq || disposed) return
    if (Hls.isSupported()) {
      // 弱网策略：大幅放宽加载超时与重试次数，按指数退避重试；
      // 缓冲目标调大，尽量在断流之前多存几秒，代价是多占一些内存与带宽。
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
        // 分片由服务端按「一个会话一个 ffmpeg」串行生成，并行拉取只会让转码反复重启，
        // 所以这里只放宽重试与超时，靠顺序加载 + 大缓冲抵抗弱网。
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
          // 会话被缓存淘汰或服务重启：重建一次（最多两次），从当前位置继续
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
      // hls.js does not reliably honour startPosition for these on-demand
      // playlists; seek explicitly so switching quality / bitrate / codec
      // continues where playback was.
      seekWhenReady(v, startAt)
      inst.loadSource(playlist)
      inst.attachMedia(v)
      hls.value = inst
    } else if (v.canPlayType('application/vnd.apple.mpegurl')) {
      // Safari 原生 HLS：无法设置请求头，使用 access_token（分片依赖会话 Cookie / 服务端改写）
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
/**
 * 记下当前播放位置。切画质/卸载时元素会先被清空 src（currentTime 归零），
 * 这种时刻直接跳过，免得把已有进度写没。
 */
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
  clearStallWatchdog()
  savePlayback()
}

/** 播放结束：忘掉进度，下次从头播放 */
function onEnded(): void {
  forgetPosition(props.entry)
  clearStallWatchdog()
  status.value = ''
}

function onModeChange(v: Mode): void {
  userPicked = true
  mode.value = v
  // 记住这次的选择，打开其它视频时沿用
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

/** 网络错误后续播：重新选源并跳回原来的位置（Range 请求从断点继续） */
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
  // 网络类错误才值得重试或换源；解码/格式错误换地址也没用，直接转码。
  if (err.code === err.MEDIA_ERR_NETWORK) {
    // 1) 网络抖动/中断：退避后续播，最多 3 次
    if (directRetries < 3) {
      status.value = ''
      void retryDirect()
      return
    }
    // 2) 多次失败后 CDN 视为不可达，回退到同源直连再试一次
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
  // 3) 浏览器无法直接播放该视频：转码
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

/** 卡顿看门狗：长时间没有进展就主动重试，避免弱网下永远停在缓冲圈上 */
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
  clearStallWatchdog()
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

// ---------- 手机全屏横屏 ----------
// 手机上进入全屏时把屏幕锁定为横屏（竖屏视频除外），退出全屏时解锁。
// Android Chrome 等支持 Screen Orientation API；iOS 的原生全屏播放器会随设备方向自动旋转，无需处理。
type LockableOrientation = ScreenOrientation & { lock?: (o: 'landscape') => Promise<void> }
const coarsePointer = typeof window !== 'undefined' && window.matchMedia?.('(pointer: coarse)').matches
let orientationLocked = false

function fullscreenElement(): Element | null {
  const d = document as Document & { webkitFullscreenElement?: Element | null }
  return document.fullscreenElement ?? d.webkitFullscreenElement ?? null
}

function isLandscapeVideo(v: HTMLVideoElement): boolean {
  const w = v.videoWidth || info.value?.video?.width || 0
  const h = v.videoHeight || info.value?.video?.height || 0
  return !w || !h || w >= h
}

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
  const v = videoRef.value
  const el = fullscreenElement()
  if (!v || !el || !(el === v || el.contains(v))) {
    unlockOrientation()
    return
  }
  const o = screen.orientation as LockableOrientation | undefined
  if (!coarsePointer || !o?.lock || !isLandscapeVideo(v)) return
  try {
    await o.lock('landscape')
    orientationLocked = true
  } catch {
    /* 浏览器不支持或不允许锁定方向 */
  }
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

onMounted(() => {
  window.addEventListener('pagehide', onPageHide)
  document.addEventListener('fullscreenchange', onFullscreenChange)
  document.addEventListener('webkitfullscreenchange', onFullscreenChange)
  // 打开即预取开头，与播放并行：命中缓存能明显缩短起播时间
  if (prefs.precacheVideo) prefetchVideo(props.entry, prefetchCtl.signal)
  // 画质沿用上次的选择（浏览器不能转码时 rememberedMode 会回落为原画直连）
  mode.value = rememberedMode()
  // 首帧不等媒体信息：先按当前画质起播（浏览器多半能直接解码，不能的话再回退），
  // 媒体信息并行返回，避免 /media/info 的探测（含 CDN 缓存探测）拖慢起播。
  directSrc = directUrl()
  // 上次看到哪儿就接着看
  const resume = getResumeTime(props.entry)
  void apply(resume)
  if (resume > 0) message.info(`已从上次的 ${formatDuration(resume)} 继续播放`, { duration: 2500 })
  void (async () => {
    try {
      const m = await mediaApi.info(props.entry.path, { silent: true })
      if (disposed) return
      info.value = m
      // 浏览器不能直接播放、且还没出画面、用户也没手动选过画质时才自动切转码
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

onBeforeUnmount(() => {
  // 先记下位置：后面会清空 src 并卸载播放器
  savePlayback(true)
  disposed = true
  applySeq++
  prefetchCtl.abort()
  clearStallWatchdog()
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
  <div class="video-preview">
    <div class="stage">
      <video
        ref="videoRef"
        class="video"
        controls
        playsinline
        preload="auto"
        :poster="mediaApi.thumbUrl(entry, 1024) || undefined"
        @error="onVideoError"
        @waiting="onWaiting"
        @stalled="onWaiting"
        @playing="onPlaying"
        @pause="savePlayback(true)"
        @ended="onEnded"
        @progress="clearStallWatchdog"
        @timeupdate="onTimeUpdate"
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
      <!-- 只保留一条小提示：缓冲/转码进度由浏览器原生播放器自己显示，不再盖一层遮罩 -->
      <transition name="fade">
        <div v-if="status" class="status-chip"><n-spin :size="14" /><span>{{ status }}</span></div>
      </transition>

      <!-- 媒体信息：半透明浮窗，悬在画面上，不再占下方一行 -->
      <transition name="fade">
        <div v-if="showInfo" class="info-float">
          <template v-if="info">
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
            <div v-else-if="info.cdn_cache?.enabled">
              <span>缓存状态</span>{{ cdnCacheSummary }}
            </div>
            <template v-if="info.cdn_cache?.enabled">
              <div v-for="n in info.cdn_cache.nodes" :key="'cdn-' + n.address" class="cdn-node">
                <span>{{ n.colo || n.address }}</span>{{ cdnNodeText(n) }}
              </div>
            </template>
          </template>
          <div v-else-if="infoLoading">读取媒体信息…</div>
          <div v-else>无法获取媒体信息（服务器可能未安装 ffmpeg）</div>
        </div>
      </transition>
    </div>

    <div class="controls">
      <n-select
        class="sel"
        size="small"
        :value="mode"
        :options="qualityOptions"
        :consistent-menu-width="false"
        @update:value="onModeChange"
      />
      <n-select
        v-if="transcoding"
        class="sel"
        size="small"
        :value="prefs.videoBitrate"
        :options="bitrateOptions"
        :consistent-menu-width="false"
        @update:value="onBitrateChange"
      />
      <n-select
        v-if="transcodePlayable && audioOptions.length > 1"
        class="sel"
        size="small"
        :value="audioTrack"
        :options="audioOptions"
        :consistent-menu-width="false"
        @update:value="onAudioChange"
      />
      <n-select
        v-if="subtitleOptions.length > 1"
        v-model:value="subtitleIdx"
        class="sel"
        size="small"
        :options="subtitleOptions"
        :consistent-menu-width="false"
      />
      <span class="spacer" />
      <a class="info-toggle" :class="{ on: showInfo }" @click="toggleInfo">
        <n-icon :component="InformationCircleOutline" /> 媒体信息
      </a>
    </div>

    <n-alert v-if="error" type="error" class="err" :bordered="false">
      <div class="err-row">
        <span>{{ error }}</span>
        <n-button size="tiny" secondary @click="retryPlayback">重试</n-button>
      </div>
    </n-alert>
  </div>
</template>

<style scoped>
.video-preview {
  width: 100%;
  height: 100%;
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 0 16px 12px;
  min-height: 0;
}
.stage {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: center;
  justify-content: center;
}
.video {
  max-width: 100%;
  max-height: 100%;
  width: 100%;
  height: 100%;
  background: #000;
  border-radius: 6px;
  outline: none;
}
/* 状态提示：顶部居中的小胶囊，不遮挡画面，也不与原生播放器的缓冲指示重复 */
.status-chip {
  position: absolute;
  top: 12px;
  left: 50%;
  transform: translateX(-50%);
  z-index: 1;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 4px 12px;
  border-radius: 999px;
  background: rgba(12, 12, 14, 0.55);
  -webkit-backdrop-filter: blur(8px);
  backdrop-filter: blur(8px);
  border: 1px solid rgba(255, 255, 255, 0.1);
  color: rgba(255, 255, 255, 0.9);
  font-size: 12.5px;
  line-height: 1.5;
  white-space: nowrap;
  pointer-events: none;
}
.controls {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}
.sel {
  width: auto;
  min-width: 120px;
  max-width: 260px;
}
.spacer {
  flex: 1;
}
.info-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: 13px;
  cursor: pointer;
  opacity: 0.8;
}
.info-toggle:hover {
  opacity: 1;
}
.info-toggle.on {
  opacity: 1;
  color: #63e2b7;
}
/* 半透明浮窗：叠在画面左上角，不挤压播放器 */
.info-float {
  position: absolute;
  top: 12px;
  left: 12px;
  z-index: 1;
  max-width: min(380px, calc(100% - 24px));
  max-height: calc(100% - 24px);
  overflow-y: auto;
  padding: 10px 12px;
  border-radius: 8px;
  background: rgba(12, 12, 14, 0.55);
  -webkit-backdrop-filter: blur(10px);
  backdrop-filter: blur(10px);
  border: 1px solid rgba(255, 255, 255, 0.12);
  color: rgba(255, 255, 255, 0.9);
  font-size: 12.5px;
  line-height: 1.6;
  pointer-events: auto;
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
.fade-enter-active,
.fade-leave-active {
  transition: opacity 0.15s;
}
.fade-enter-from,
.fade-leave-to {
  opacity: 0;
}
.err {
  flex-shrink: 0;
}
.err-row {
  display: flex;
  align-items: center;
  gap: 12px;
  justify-content: space-between;
}
</style>
