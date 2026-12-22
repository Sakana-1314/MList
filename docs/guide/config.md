# 配置

完整说明见 [`server/config.example.yaml`](https://github.com/Sakana-1314/MList/blob/main/server/config.example.yaml)。

**所有配置都在配置文件里，修改后重启进程生效**（没有「系统设置」表单）。
升级到本版本时，原先保存在数据库里的运行时选项不再生效，请把需要保留的值写进 `config.yaml`，
否则回落到默认值。

| 配置 | 默认值 | 说明 |
| --- | --- | --- |
| `listen` | `:8080` | Web / API / WebDAV 监听地址（`MLIST_LISTEN`） |
| `data_dir` | `./data` | 数据库、密钥、Samba 状态（`MLIST_DATA_DIR`） |
| `cache_dir` | `<data_dir>/cache` | 预览图与转码分片 |
| `ffmpeg` / `ffprobe` | `ffmpeg` / `ffprobe` | 可执行文件路径 |
| `session_ttl` | `168h` | 网页登录有效期 |
| `admin.username` / `admin.password` | `admin` / `admin123` | 初始管理员，仅在没有任何用户时创建 |
| `smb.*` | | smbd / smbpasswd 路径、自动创建系统账户、账户名前缀、force user |
| `services.*` | 见示例 | WebDAV / S3 / SMB 开关、S3 / SMB 端口、SMB 工作组 |
| `transcode.*` | 见示例 | 编码器、编码预设、最大并发转码数、分片时长 |
| `cache.*` | 见示例 | 预览图 / 转码缓存的保留时长（0 = 永不过期）与容量上限、清理间隔 |
| `search.*` | 见示例 | 定时重建索引间隔、文件系统监听 |
| `cdn.*` | 见示例 | CDN 缓存预热（域名由 `MLIST_CDN_DOMAIN` 提供） |
| `log_level` | `info` | debug / info / warn / error |

## 缓存

- `cache.thumb_ttl_hours` / `cache.transcode_ttl_hours`：在最后一次访问后保留多久，
  `0` = 永不过期（只在超出容量上限时按 LRU 淘汰）。
- `cache.thumb_max_mb` / `cache.transcode_max_mb`：容量上限。
- `cache.cleanup_interval_minutes`：后台清理间隔。

「清理过期」只删除已过期项，不会因为清理而丢掉仍可复用的缓存。

## 转码

- `transcode.encoder`：`libx264` / `h264_videotoolbox` / `h264_nvenc` / `h264_qsv` / `h264_vaapi`。
  配置的编码器决定使用哪套硬件；**输出统一为 HEVC**（对应的 hevc_ 编码器，
  软件编码为 libx265）。服务器没有 HEVC 编码器时转码不可用，只能直连播放。
- 转码码率只有三档：`2000`、`5000`、`10000` kbps；省略时按画质档的默认值
  （原画/1080p = 10 Mbps，720p = 5 Mbps，480p = 2 Mbps）。
- `transcode.preset`：越快画质越低（`ultrafast` … `medium`）。
- `transcode.max_sessions`：同时运行的 ffmpeg 进程上限。
- `transcode.segment_seconds`：HLS 分片时长（2–20 秒）。

## 搜索

- `search.reindex_interval_minutes`：定时全量重建间隔（`0` 关闭）。
- `search.watch`：是否用文件系统事件增量更新。

## CDN 缓存预热

把视频文件通过 CDN 域名请求一遍，让 Cloudflare 等边缘节点缓存下来，
之后播放器直接命中边缘，不再回源。域名只能通过环境变量配置：

| 环境变量 | 说明 |
| --- | --- |
| `MLIST_CDN_DOMAIN` | CDN 域名（如 `https://files.example.com`），留空关闭 |
| `MLIST_CDN_PATHS` | 要扫描的虚拟路径，逗号分隔，默认全部桶 |
| `MLIST_CDN_MAX_FILE_MB` | 跳过的单文件大小上限（MB），默认 512 |
| `MLIST_CDN_SCHEDULE` | 定时预热时段，默认 `01:00-06:00` |
| `MLIST_CDN_CONCURRENCY` | 同时预热的文件数，默认 2 |

要点：

- 视频地址复用常规的 `/api/v1/fs/raw`：在原有登录凭据之外，还接受**永久有效的
  固定签名**（`v` 与 `s`，不含时间戳），并绑定文件内容版本（大小 + 修改时间）。
  文件不变则 URL 不变、可长期缓存；文件变化后 URL 随之改变，CDN 自然换用新的
  缓存条目。
- 响应带 `Cache-Control: public` 与长 `max-age`；文件名通过
  `Content-Disposition` 提供，URL 不需要文件名后缀。Cloudflare 侧需对
  `/api/v1/fs/raw` 且带签名参数（`s=`）的请求开启缓存，可用一条
  Cache Rule 实现（本仓库的部署已配置）。
- 预热通过腾讯 DoH JSON 接口（`https://doh.pub/dns-query`）解析域名，
  对每个 A/AAAA 地址各请求一次，并读取 `cf-cache-status` 确认 `HIT`；
  `DYNAMIC` / `BYPASS` 会记录为「不可缓存」。
- 预热默认只在**每天 01:00–06:00**（服务器本地时间）进行，可用
  `cdn.schedule` / `MLIST_CDN_SCHEDULE` 修改（支持 `22:00-06:00` 这类跨午夜时段）；
  时段结束时正在进行的预热会暂停，下一时段自动继续。
- 已生成的转码分片也会一起预热：播放时产生的 HLS 输出保留在转码缓存里，
  预热任务会连同播放列表和分片一起推到边缘（不会为了预热额外转码）。
- 预热结果保存在 `data/cdn-warm.json`，重启后只补查未命中与新增文件。
- 管理员可在 `GET /api/v1/admin/cdn` 查看进度，`POST /api/v1/admin/cdn/warm`
  立即触发一轮。

## 浏览器缓存与前端预缓存

- 视频（`/api/v1/fs/raw`）响应带 `ETag`，并返回 `Cache-Control: private`：
  URL 带内容版本 `v`（由文件大小与修改时间生成，Web 端自动附加）时为
  `max-age=86400, immutable`，不带时只有 5 分钟。`private` 只允许**浏览器**缓存，
  反向代理与 CDN 拿不到登录态内容，只有带签名的直链才是 `public`。
- 非视频类型仍为 `private, no-store`：文本、HTML、SVG 可能含敏感或可执行内容。
- Web 端在目录列表到手后预取前 8 个视频：小文件整段、大文件只预取开头 4 MiB
  （2 路并发），配置了 CDN 时同时让边缘节点缓存。省流模式、2G/3G、非 4G 蜂窝网络
  或页面不可见时自动跳过；可在「账号设置 → 播放」里关闭。
