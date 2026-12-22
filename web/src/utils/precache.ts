/**
 * 前端预缓存：把视频提前放进浏览器缓存，配置了 CDN 时同时让边缘节点缓存。
 *
 * 前提是 `/fs/raw` 对视频返回可缓存响应头（`private` + `ETag`，URL 带内容版本时
 * `immutable`）。预取只是体验优化，因此有节制：
 *
 * - 单次目录预取最多 8 个、并发 2 个请求；
 * - 小文件整段拉取（CDN 只有在整段响应流过之后才会缓存整个对象），大文件只拉开头；
 * - 省流模式、2G/3G、非 4G 蜂窝网络、页面不可见时直接跳过；
 * - 失败静默，不弹提示，也不影响播放本身。
 */
import type { Entry } from '@/api/types'
import { fsApi } from '@/api/fs'
import { createLimiter, withRetry } from './retry'

/** 不超过该大小的视频整段预取 */
const FULL_FETCH_MAX = 8 * 1024 * 1024
/** 大视频只预取开头这么多字节，够起播与 CDN 预热 */
const HEAD_BYTES = 4 * 1024 * 1024
/** 开头按块并发拉取 */
const CHUNK_BYTES = 2 * 1024 * 1024
/** 一次目录预取最多处理多少个视频 */
const MAX_TARGETS = 8
/** 同时在途的预取请求数 */
const CONCURRENCY = 2

const limiter = createLimiter(CONCURRENCY)
/** 正在预取的 URL → 任务，避免重复请求（目录预取与播放器预取会重叠） */
const inflight = new Map<string, Promise<void>>()

interface ConnectionLike {
  saveData?: boolean
  effectiveType?: string
  type?: string
}

/** 当前网络与页面状态是否适合预取 */
export function shouldPrefetch(): boolean {
  if (typeof window === 'undefined' || typeof navigator === 'undefined') return false
  if (document.visibilityState === 'hidden') return false
  const c = (navigator as Navigator & { connection?: ConnectionLike }).connection
  if (c?.saveData) return false
  if (c?.effectiveType && ['slow-2g', '2g', '3g'].includes(c.effectiveType)) return false
  // 蜂窝网络只在 4G 及以上预取，避免消耗用户流量
  if (c?.type === 'cellular' && c.effectiveType !== '4g') return false
  return true
}

function httpError(status: number): Error & { status: number } {
  const err = new Error(`HTTP ${status}`) as Error & { status: number }
  err.status = status
  return err
}

/** 取一段字节后丢弃：目的是让响应进入浏览器缓存，而不是拿数据 */
async function fetchRange(url: string, range: [number, number], signal: AbortSignal): Promise<void> {
  await withRetry(
    async () => {
      const res = await fetch(url, {
        headers: { Range: `bytes=${range[0]}-${range[1]}` },
        credentials: 'same-origin',
        signal,
      })
      if (res.status === 416) return // 实际长度比预期短，不重试
      if (!res.ok) throw httpError(res.status)
      await res.arrayBuffer()
    },
    { retries: 2, signal },
  )
}

/** 取整个文件（不带宽请求头），让 CDN 存下完整对象 */
async function fetchWhole(url: string, signal: AbortSignal): Promise<void> {
  await withRetry(
    async () => {
      const res = await fetch(url, { credentials: 'same-origin', signal })
      if (!res.ok) throw httpError(res.status)
      await res.arrayBuffer()
    },
    { retries: 2, signal },
  )
}

/** 预取一个视频：小文件整段，大文件只取开头若干块（并发） */
function prefetch(entry: Entry, signal: AbortSignal): Promise<void> {
  const url = fsApi.videoUrl(entry)
  const running = inflight.get(url)
  if (running) return running

  const task = (async () => {
    if (entry.size > 0 && entry.size <= FULL_FETCH_MAX) {
      await limiter(() => fetchWhole(url, signal))
      return
    }
    const head = entry.size > 0 ? Math.min(HEAD_BYTES, entry.size) : HEAD_BYTES
    const ranges: Array<[number, number]> = []
    for (let start = 0; start < head; start += CHUNK_BYTES) {
      ranges.push([start, Math.min(start + CHUNK_BYTES, head) - 1])
    }
    await Promise.all(ranges.map((r) => limiter(() => fetchRange(url, r, signal))))
  })().catch(() => {
    /* 预取失败不影响播放 */
  })

  inflight.set(url, task)
  void task.finally(() => inflight.delete(url))
  return task
}

/** 播放器打开某个视频时预取开头：与播放并行，命中缓存后起播更快 */
export function prefetchVideo(entry: Entry, signal: AbortSignal): void {
  if (entry.is_dir || entry.kind !== 'video' || !shouldPrefetch()) return
  void prefetch(entry, signal)
}

/** 目录列表渲染后预取前几个视频；是否启用由调用方按用户偏好判断 */
export function prefetchVideos(entries: Entry[], signal: AbortSignal): void {
  if (!shouldPrefetch()) return
  const targets = entries.filter((e) => !e.is_dir && e.kind === 'video').slice(0, MAX_TARGETS)
  if (!targets.length) return

  // 等列表先渲染出来，再开始抢带宽
  const start = (): void => {
    for (const e of targets) {
      if (signal.aborted) return
      void prefetch(e, signal)
    }
  }
  const ric = (window as Window & { requestIdleCallback?: (cb: () => void, opts?: { timeout?: number }) => number })
    .requestIdleCallback
  if (ric) ric(start, { timeout: 3000 })
  else setTimeout(start, 300)
}
