/**
 * 视频播放位置记忆：按文件路径记录上次看到哪儿，下次打开同一个视频继续播放。
 *
 * 记录存在 localStorage，每个浏览器各自一份。记录里带文件大小与修改时间，
 * 文件内容一变就当作没看过——避免「换了内容还从头跳到旧位置」。
 */
import type { Entry } from '@/api/types'

type EntryKey = Pick<Entry, 'path' | 'size' | 'mod_time'>

const KEY = 'ml_video_positions'
/** 最多记多少个视频，超出后淘汰最久没看的 */
const MAX_ENTRIES = 300
/** 少于这么多秒不记录：刚打开就关掉不该影响下次 */
const MIN_KEEP = 5
/** 距离结尾这么多秒内视为看完，下次从头播放 */
const END_MARGIN = 10

interface Position {
  /** 播放位置（秒） */
  t: number
  /** 总时长（秒），未知为 0 */
  dur: number
  /** 记录时间（毫秒时间戳），用于淘汰 */
  at: number
  /** 文件大小与修改时间：任一变化都说明内容变了，记录作废 */
  size: number
  mod: string
}

function storage(): Storage | null {
  try {
    return typeof localStorage === 'undefined' ? null : localStorage
  } catch {
    return null // 隐私模式下访问 localStorage 会直接抛错
  }
}

function readAll(): Record<string, Position> {
  const ls = storage()
  if (!ls) return {}
  try {
    const raw = ls.getItem(KEY)
    if (!raw) return {}
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object') return {}
    return parsed as Record<string, Position>
  } catch {
    return {}
  }
}

function writeAll(all: Record<string, Position>): void {
  const ls = storage()
  if (!ls) return
  try {
    ls.setItem(KEY, JSON.stringify(all))
  } catch {
    /* 配额满或不可写时静默放弃：记不住进度不影响播放 */
  }
}

/** 上次看到的位置（秒）；没有记录、内容已变化或已接近结尾时返回 0 */
export function getResumeTime(e: EntryKey): number {
  const p = readAll()[e.path]
  if (!p) return 0
  if (p.size !== e.size || p.mod !== e.mod_time) return 0
  if (!Number.isFinite(p.t) || p.t < MIN_KEEP) return 0
  if (p.dur > 0 && p.t > p.dur - END_MARGIN) return 0
  return Math.floor(p.t)
}

/**
 * 记录播放位置。
 *
 * - 刚开头（< MIN_KEEP）只跳过不删除：可能是误触、加载失败或刚开始缓冲，
 *   删除会把之前记住的进度一起清掉；
 * - 已经看到结尾则删除记录，下次从头播放。
 */
export function savePosition(e: EntryKey, t: number, dur: number): void {
  if (!Number.isFinite(t)) return
  const all = readAll()
  const finished = dur > 0 && t > dur - END_MARGIN
  if (finished) {
    if (all[e.path]) {
      delete all[e.path]
      writeAll(all)
    }
    return
  }
  if (t < MIN_KEEP) return
  all[e.path] = {
    t: Math.floor(t),
    dur: dur > 0 && Number.isFinite(dur) ? Math.floor(dur) : 0,
    at: Date.now(),
    size: e.size,
    mod: e.mod_time,
  }
  const keys = Object.keys(all)
  if (keys.length > MAX_ENTRIES) {
    keys.sort((a, b) => all[a].at - all[b].at)
    for (const k of keys.slice(0, keys.length - MAX_ENTRIES)) delete all[k]
  }
  writeAll(all)
}

/** 忘记某个视频的播放位置（播放结束时调用） */
export function forgetPosition(e: Pick<Entry, 'path'>): void {
  const all = readAll()
  if (!all[e.path]) return
  delete all[e.path]
  writeAll(all)
}
