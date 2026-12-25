import { buildUrl, http, request, withToken, type RequestOptions } from './http'
import { arr, normEntry } from './normalize'
import type {
  BatchResult,
  Entry,
  ListResponse,
  SearchParams,
  SearchResponse,
  TextResponse,
  TransferRequest,
} from './types'

function normBatch(r: BatchResult | undefined): BatchResult {
  return { succeeded: arr(r?.succeeded), failed: arr(r?.failed) }
}

/**
 * 视频的内容版本（大小 + 修改时间）。只作为浏览器缓存键拼进 URL，服务端不校验：
 * 内容一变版本就变，URL 也就跟着变，旧缓存自然失效。
 */
function cacheVersion(e: Pick<Entry, 'size' | 'mod_time'>): string {
  return `${e.size}-${e.mod_time}`
}

/**
 * 该地址是否值得用：只有当前页面本身就从同一个域名访问时才用签名直链。
 *
 * 局域网访问时用 CDN 域名等于绕一圈公网——实测同一文件：同源 `/fs/raw`
 * 首字节 2–3 ms，而 CDN 直链即便边缘已缓存（`cf-cache-status: HIT`）也要 5–6 s。
 * 反过来，远程访问（页面本身就在 CDN 域名下）用直链才能吃到边缘缓存。
 */
export function sameOriginAs(url: string | undefined): boolean {
  if (!url || typeof location === 'undefined') return false
  try {
    return new URL(url, location.href).host === location.host
  } catch {
    return false
  }
}

export const fsApi = {
  /**
   * 列出目录。
   *
   * digest=false 时不计算内容指纹（缩略图 URL 需要它）；light=true 更进一步，
   * 连媒体头也不读，只返回名称、大小、时间与权限——目录选择器用这一档。
   */
  async list(path: string, opts: RequestOptions & { digest?: boolean; light?: boolean } = {}): Promise<ListResponse> {
    const { digest = true, light = false, ...rest } = opts
    const r = await http.get<ListResponse>('/fs/list', {
      ...rest,
      query: { path, digest: digest ? undefined : 0, light: light ? 1 : undefined },
    })
    return {
      path: r.path ?? path,
      writable: !!r.writable,
      entries: arr(r.entries).map(normEntry),
      meta_pending: !!r.meta_pending,
    }
  },
  async stat(path: string, opts?: RequestOptions): Promise<Entry> {
    return normEntry(await http.get<Entry>('/fs/stat', { ...opts, query: { path } }))
  },
  text(path: string, opts?: RequestOptions): Promise<TextResponse> {
    return http.get<TextResponse>('/fs/text', { ...opts, query: { path } })
  },
  /** 以原始请求体写入文件（小文件，如文本编辑保存）；大文件上传请使用 uploads store（带进度）。 */
  writeFile(path: string, body: BodyInit, overwrite = false): Promise<Entry> {
    return request<Entry>('PUT', '/fs/file', {
      query: { path, overwrite },
      rawBody: body,
      headers: { 'Content-Type': 'application/octet-stream' },
    })
  },
  mkdir(path: string): Promise<Entry> {
    return http.post<Entry>('/fs/mkdir', { path })
  },
  rename(path: string, name: string): Promise<Entry> {
    return http.post<Entry>('/fs/rename', { path, name })
  },
  async move(req: TransferRequest): Promise<BatchResult> {
    return normBatch(await http.post<BatchResult>('/fs/move', req))
  },
  async copy(req: TransferRequest): Promise<BatchResult> {
    return normBatch(await http.post<BatchResult>('/fs/copy', req))
  },
  async remove(paths: string[]): Promise<BatchResult> {
    return normBatch(await http.post<BatchResult>('/fs/delete', { paths }))
  },
  async search(params: SearchParams, opts?: RequestOptions): Promise<SearchResponse> {
    const r = await http.get<SearchResponse>('/fs/search', {
      ...opts,
      query: { q: params.q, path: params.path, kind: params.kind, limit: params.limit },
    })
    return {
      results: arr(r.results).map((x) => ({ ...normEntry(x), matches: arr(x.matches) })),
      total: r.total ?? 0,
      indexing: !!r.indexing,
      took_ms: r.took_ms ?? 0,
    }
  },

  /** 原始文件 URL（不含令牌），用于 fetch。文件名由 Content-Disposition 提供。 */
  rawPath(path: string, download = false): string {
    return buildUrl('/fs/raw', { path, download: download || undefined })
  },
  /** 原始文件 URL（含 access_token），用于 <img>/<video>/<iframe>/<a>。 */
  rawUrl(path: string, download = false): string {
    return withToken(fsApi.rawPath(path, download))
  },
  /**
   * 视频播放地址。
   *
   * 页面就在 CDN 域名下时用永久签名直链（边缘可缓存）；否则用带内容版本的
   * 同源地址——服务端对视频返回可缓存响应头，浏览器仍能长期缓存，且不经过公网。
   */
  videoUrl(e: Pick<Entry, 'path' | 'size' | 'mod_time' | 'cdn_url'>): string {
    if (e.cdn_url && sameOriginAs(e.cdn_url)) return e.cdn_url
    return withToken(buildUrl('/fs/raw', { path: e.path, v: cacheVersion(e) }))
  },
  uploadPath(path: string, overwrite: boolean): string {
    return buildUrl('/fs/file', { path, overwrite })
  },
}
