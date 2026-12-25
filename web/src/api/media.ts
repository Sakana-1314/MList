import { buildUrl, http, withToken, type RequestOptions } from './http'
import { normMediaInfo } from './normalize'
import type { Entry, MediaInfo, TranscodeRequest, TranscodeResponse } from './types'

export type ThumbSize = 128 | 256 | 512 | 1024

export const mediaApi = {
  /**
   * 预览图地址：只带内容摘要与签名（签名不过期），因此无需 access_token，
   * 也不会把文件路径暴露在 URL 里。不可预览时返回空串。
   */
  thumbUrl(entry: Pick<Entry, 'thumb' | 'thumb_sig'>, size: ThumbSize = 256): string {
    if (!entry.thumb) return ''
    return buildUrl('/media/thumb', { d: entry.thumb, s: entry.thumb_sig, size })
  },
  /**
   * 媒体信息。cdn 为 true 时才让服务端探测各 CDN 边缘节点的缓存状态
   * （要逐个节点访问外网，很慢），播放时不要带。
   */
  async info(path: string, opts?: RequestOptions & { cdn?: boolean }): Promise<MediaInfo> {
    const { cdn = false, ...rest } = opts ?? {}
    // 弱网下媒体信息经常「慢但最终成功」：多试几次，失败也不影响播放（播放器按直连先起播）
    return normMediaInfo(
      await http.get<MediaInfo>('/media/info', { retry: 3, ...rest, query: { path, cdn: cdn ? 1 : undefined } }),
    )
  },
  transcode(req: TranscodeRequest, opts?: RequestOptions): Promise<TranscodeResponse> {
    // 服务端按「内容指纹 + 画质 + 码率 + 音轨」派生会话 ID，重复创建是幂等的，可以安全重试
    return http.post<TranscodeResponse>('/media/transcode', req, { retry: 2, ...opts })
  },
  stopHls(id: string): Promise<void> {
    return http.del<void>(`/media/hls/${encodeURIComponent(id)}`, { silent: true })
  },
  /** 音频实时转码 MP3 流 */
  audioStreamUrl(path: string, start?: number): string {
    return withToken(buildUrl('/media/audio', { path, start: start ? Math.floor(start) : undefined }))
  },
  /** 内嵌字幕：index 为 MediaInfo.subtitles 下标 */
  embeddedSubtitleUrl(videoPath: string, index: number): string {
    return withToken(buildUrl('/media/subtitle', { path: videoPath, index }))
  },
  /** 外挂字幕：path 为字幕文件虚拟路径 */
  externalSubtitleUrl(subtitlePath: string): string {
    return withToken(buildUrl('/media/subtitle', { path: subtitlePath }))
  },
}
