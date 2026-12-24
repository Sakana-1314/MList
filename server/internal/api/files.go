package api

import (
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/Sakana-1314/MList/server/internal/cdn"
	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// @Summary     列出目录
// @Description 返回该目录下的文件与子目录；省略 path 时为虚拟根目录 /。
// @Description 每个条目带预览图摘要 thumb 与签名 thumb_sig，可直接用于获取预览图接口。
// @Description 图片带 width/height，视频带 duration 与分辨率。MP4/MOV/MKV 与常见图片
// @Description 直接读取文件头，无需转码；其他容器改由后台探测，此时响应的 meta_pending
// @Description 为 true，稍后重新请求列表即可拿到。
// @Description 每个可预览文件的内容指纹（thumb）需要读文件首尾，目录大时是主要开销；
// @Description 不需要预览的场景（目录选择器等）传 digest=false 可完全跳过这部分读取。
// @Description light=true 更进一步：指纹与媒体头都不读，只返回名称、大小、时间与权限。
// @Tags     文件
// @Produce  json
// @Param    path query string false "目录的虚拟路径，省略时为根目录 /" default(/)
// @Param    digest query boolean false "为 false 时不计算内容指纹（不需要缩略图时更快）" default(true)
// @Param    light query boolean false "为 true 时不读任何文件内容：不算指纹、不读媒体头，只返回名称/大小/时间/权限" default(false)
// @Success  200 {object} ListResponse "该目录下的条目列表"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  404 {object} ErrorResponse "目录不存在"
// @Security bearerAuth
// @Router   /fs/list [get]
func (a *API) fsList(c *gin.Context) {
	p := c.DefaultQuery("path", "/")
	fsys := a.fs(c)
	// Content fingerprints and media headers exist so the client can render a
	// listing. Callers that only need names (directory pickers, scripts) skip them.
	if truthy(c.Query("light")) {
		fsys = fsys.WithoutDigests().WithoutMediaMeta()
	} else if v := c.Query("digest"); v != "" {
		if want, err := strconv.ParseBool(v); err == nil && !want {
			fsys = fsys.WithoutDigests()
		}
	}
	entries, writable, err := fsys.List(p)
	if err != nil {
		fail(c, err)
		return
	}
	a.signEntries(entries)
	c.JSON(http.StatusOK, ListResponse{Path: vfs.CleanPath(p), Writable: writable, Entries: entries,
		MetaPending: anyMetaPending(entries)})
}

// anyMetaPending reports whether some entry's duration/resolution is still
// being probed in the background, so the client knows to refresh.
func anyMetaPending(entries []vfs.Entry) bool {
	for i := range entries {
		if entries[i].MetaPending {
			return true
		}
	}
	return false
}

// @Summary     获取文件信息
// @Description 返回单个文件或目录的条目信息，字段与列出目录的条目一致。
// @Tags     文件
// @Produce  json
// @Param    path query string true "文件或目录的虚拟路径"
// @Success  200 {object} vfs.Entry "该文件或目录的信息"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  404 {object} ErrorResponse "文件或目录不存在"
// @Security bearerAuth
// @Router   /fs/stat [get]
func (a *API) fsStat(c *gin.Context) {
	e, err := a.fs(c).Stat(c.Query("path"))
	if err != nil {
		fail(c, err)
		return
	}
	a.signEntry(e)
	c.JSON(http.StatusOK, e)
}

// activeTypes can run script when rendered by the browser; they are sandboxed.
var activeTypes = map[string]bool{
	"text/html": true, "image/svg+xml": true, "application/xhtml+xml": true, "text/xml": true, "application/xml": true,
}

// @Summary     读取原始文件
// @Description 以流的形式返回文件内容，支持 Range 请求，可用于断点续传与拖动进度。
// @Description 响应头带 Content-Type 与 Accept-Ranges；download 为 true 时以附件形式下载（Content-Disposition: attachment）。
// @Description 对可能被浏览器执行脚本的类型会附加 CSP sandbox。
// @Description 除登录凭据外，还可以携带服务端签发的永久签名（v 与 s）：签名不包含时间戳，仅供 CDN 回源使用，
// @Description 响应会带 Cache-Control: public 与长 max-age，供 CDN 按签名参数缓存整个对象。
// @Description 视频文件按内容版本缓存：视频响应带 ETag，并在 URL 带 v（内容版本）时返回
// @Description Cache-Control: private, max-age=86400, immutable，浏览器可长期缓存并支持 Range 续传；
// @Description 不带 v 时只缓存 5 分钟。其它类型仍返回 private, no-store。
// @Tags     文件
// @Param    path query string true "文件的虚拟路径"
// @Param    download query boolean false "为 true 时以附件形式下载（Content-Disposition: attachment）"
// @Param    v query string false "内容版本（由文件大小与修改时间生成；登录态请求带上它即可让浏览器长期缓存）"
// @Param    s query string false "服务端签发的永久签名（CDN 直链使用，与 v 配对）"
// @Success  200 {string} binary "完整文件内容；响应头带 Content-Type 与 Accept-Ranges"
// @Success  206 {string} binary "Range 请求命中的部分内容"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效，且未提供有效签名"
// @Failure  404 {object} ErrorResponse "文件不存在"
// @Security bearerAuth
// @Router   /fs/raw [get]
func (a *API) fsRaw(c *gin.Context) {
	if version, ok := c.Get(ctxSignedVersion); ok {
		a.serveSignedRaw(c, version.(string))
		return
	}
	serveRaw(c, a.fs(c), c.Query("path"))
}

// serveSignedRaw serves a file authorized by the permanent CDN signature. The
// path resolves against every bucket: the signature is the capability, so the
// response must not depend on one user's grants. The Cache-Control header is
// what makes an edge cache store the object instead of proxying every viewer
// to this server.
func (a *API) serveSignedRaw(c *gin.Context, version string) {
	vp := vfs.CleanPath(c.Query("path"))
	fsys, err := a.cdnFS()
	if err != nil {
		fail(c, err)
		return
	}
	f, fi, err := fsys.Open(vp)
	if err != nil {
		fail(c, err)
		return
	}
	defer f.Close()
	if cdn.Version(fi.Size(), fi.ModTime()) != version {
		// The file changed after the URL was signed: the old cache entry is
		// stale, so the URL must stop working instead of serving new bytes
		// under a URL the CDN was told is immutable.
		c.AbortWithStatusJSON(http.StatusForbidden, ErrorResponse{Error: "文件已变化，请使用新的链接"})
		return
	}
	h := c.Writer.Header()
	h.Set("Content-Type", vfs.MimeOf(fi.Name(), false))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	disposition := "inline"
	if d := c.Query("download"); d == "1" || d == "true" {
		disposition = "attachment"
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": fi.Name()}))
	h.Set("X-Robots-Tag", "noindex, nofollow")
	if base, _, _ := strings.Cut(h.Get("Content-Type"), ";"); activeTypes[base] {
		h.Set("Content-Security-Policy", "sandbox")
	}
	h.Set("ETag", fmt.Sprintf("%q", version))
	http.ServeContent(c.Writer, c.Request, "", fi.ModTime(), f)
}

// serveRaw streams the file at vpath of fsys (Range, download, sandboxing of
// active content).
func serveRaw(c *gin.Context, fsys *vfs.FS, vpath string) {
	f, fi, err := fsys.Open(vpath)
	if err != nil {
		fail(c, err)
		return
	}
	defer f.Close()
	ct := vfs.MimeOf(fi.Name(), false)
	h := c.Writer.Header()
	h.Set("Content-Type", ct)
	h.Set("X-Content-Type-Options", "nosniff")
	if vfs.KindOf(fi.Name(), false) == vfs.KindVideo {
		// 视频值得缓存：播放器会分块（Range）反复请求同一地址，弱网下命中缓存能直接省掉回源。
		// 只让浏览器缓存（private），反向代理/CDN 仍拿不到登录态内容；ETag 让条件请求与
		// If-Range 续传可用。URL 带内容版本 v 时内容不会变，可以长期缓存；不带时保守 5 分钟。
		h.Set("ETag", fmt.Sprintf("%q", cdn.Version(fi.Size(), fi.ModTime())))
		if c.Query("v") != "" {
			h.Set("Cache-Control", "private, max-age=86400, immutable")
		} else {
			h.Set("Cache-Control", "private, max-age=300")
		}
	} else {
		// 文本/HTML/SVG 等不进浏览器缓存，避免把敏感内容或可执行内容留在磁盘上。
		h.Set("Cache-Control", "private, no-store")
	}
	disposition := "inline"
	if d := c.Query("download"); d == "1" || d == "true" {
		disposition = "attachment"
	}
	h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": fi.Name()}))
	base, _, _ := strings.Cut(ct, ";")
	if activeTypes[base] {
		h.Set("Content-Security-Policy", "sandbox")
	}
	http.ServeContent(c.Writer, c.Request, "", fi.ModTime(), f)
}

const maxTextSize = 4 << 20

// @Summary     读取文本文件
// @Description 按 UTF-8 返回文件文本，最大读取 4 MiB。
// @Description 超出部分会被截断，并通过 truncated 标记。
// @Tags     文件
// @Produce  json
// @Param    path query string true "文本文件的虚拟路径"
// @Success  200 {object} TextResponse "文本内容"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  404 {object} ErrorResponse "文件不存在"
// @Security bearerAuth
// @Router   /fs/text [get]
func (a *API) fsText(c *gin.Context) { serveText(c, a.fs(c), c.Query("path")) }

// serveText returns the text of the file at vpath of fsys, decoding GB18030
// when it is not UTF-8.
func serveText(c *gin.Context, fsys *vfs.FS, vpath string) {
	f, fi, err := fsys.Open(vpath)
	if err != nil {
		fail(c, err)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxTextSize))
	if err != nil {
		fail(c, err)
		return
	}
	truncated := fi.Size() > maxTextSize
	if truncated {
		// Don't cut a multi-byte character in half.
		for i := 0; i < 3 && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	content := string(b)
	if !utf8.Valid(b) {
		if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes(b); err == nil {
			content = string(dec)
		}
	}
	c.JSON(http.StatusOK, TextResponse{Content: content, Truncated: truncated})
}

// @Summary     上传文件
// @Description 请求体为文件内容，自动创建不存在的父目录。
// @Description overwrite 为 false（默认）时，目标已存在则返回 409。
// @Tags     文件
// @Accept   application/octet-stream
// @Produce  json
// @Param    path query string true "目标文件的完整虚拟路径"
// @Param    overwrite query boolean false "目标已存在时是否覆盖；为 false 时返回 409" default(false)
// @Param    请求体 body string true "文件内容"
// @Success  201 {object} vfs.Entry "上传成功，返回新文件的条目信息"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Failure  409 {object} ErrorResponse "目标文件已存在且未允许覆盖"
// @Security bearerAuth
// @Router   /fs/file [put]
func (a *API) fsPut(c *gin.Context) {
	overwrite, _ := strconv.ParseBool(c.DefaultQuery("overwrite", "false"))
	e, err := a.fs(c).WriteFile(c.Query("path"), c.Request.Body, overwrite)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, e)
}

// @Summary     新建目录
// @Description 创建目录，并自动创建不存在的父目录。
// @Tags     文件
// @Accept   json
// @Produce  json
// @Param    请求体 body MkdirRequest true "新目录路径"
// @Success  201 {object} vfs.Entry "目录创建成功，返回新目录的条目信息"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Security bearerAuth
// @Router   /fs/mkdir [post]
func (a *API) fsMkdir(c *gin.Context) {
	var req MkdirRequest
	if !bind(c, &req) {
		return
	}
	e, err := a.fs(c).Mkdir(req.Path)
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusCreated, e)
}

// @Summary     重命名
// @Description 在同一目录内重命名文件或目录，name 为不含路径的新名称。
// @Tags     文件
// @Accept   json
// @Produce  json
// @Param    请求体 body RenameRequest true "原路径与新名称"
// @Success  200 {object} vfs.Entry "重命名成功，返回更新后的条目信息"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Security bearerAuth
// @Router   /fs/rename [post]
func (a *API) fsRename(c *gin.Context) {
	var req RenameRequest
	if !bind(c, &req) {
		return
	}
	e, err := a.fs(c).Rename(req.Path, strings.TrimSpace(req.Name))
	if err != nil {
		fail(c, err)
		return
	}
	c.JSON(http.StatusOK, e)
}

type batchFailure struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type batchResult struct {
	Succeeded []string       `json:"succeeded"`
	Failed    []batchFailure `json:"failed"`
}

func (b *batchResult) add(p string, err error) {
	if err != nil {
		if statusOf(err) >= 500 {
			slog.Error("batch operation failed", "path", p, "err", err)
		}
		b.Failed = append(b.Failed, batchFailure{p, publicMessage(err)})
	} else {
		b.Succeeded = append(b.Succeeded, p)
	}
}

func (a *API) transfer(c *gin.Context, op func(fsys *vfs.FS, src, dst string, overwrite bool) error) {
	var req TransferRequest
	if !bind(c, &req) {
		return
	}
	fsys := a.fs(c)
	res := batchResult{Succeeded: []string{}, Failed: []batchFailure{}}
	for _, src := range req.Sources {
		src = vfs.CleanPath(src)
		res.add(src, op(fsys, src, path.Join(vfs.CleanPath(req.DestDir), path.Base(src)), req.Overwrite))
	}
	c.JSON(http.StatusOK, res)
}

// @Summary     移动文件
// @Description 把多个条目移动到目标目录，可以跨授权目录。
// @Description overwrite 为 true 时覆盖同名目标；逐个条目返回成功与失败，部分失败不影响其余条目。
// @Tags     文件
// @Accept   json
// @Produce  json
// @Param    请求体 body TransferRequest true "源路径、目标目录与是否覆盖"
// @Success  200 {object} BatchResult "每个条目的处理结果（成功与失败分别列出）"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Security bearerAuth
// @Router   /fs/move [post]
func (a *API) fsMove(c *gin.Context) {
	a.transfer(c, func(fsys *vfs.FS, src, dst string, ow bool) error { return fsys.Move(src, dst, ow) })
}

// @Summary     复制文件
// @Description 把多个条目复制到目标目录。
// @Description overwrite 为 true 时覆盖同名目标；逐个条目返回成功与失败。
// @Tags     文件
// @Accept   json
// @Produce  json
// @Param    请求体 body TransferRequest true "源路径、目标目录与是否覆盖"
// @Success  200 {object} BatchResult "每个条目的处理结果（成功与失败分别列出）"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Security bearerAuth
// @Router   /fs/copy [post]
func (a *API) fsCopy(c *gin.Context) {
	a.transfer(c, func(fsys *vfs.FS, src, dst string, ow bool) error { return fsys.Copy(src, dst, ow) })
}

// @Summary     删除文件
// @Description 删除给定的条目，目录会被递归删除。
// @Description 逐个条目返回成功与失败。
// @Tags     文件
// @Accept   json
// @Produce  json
// @Param    请求体 body DeleteRequest true "要删除的路径列表"
// @Success  200 {object} BatchResult "每个条目的处理结果（成功与失败分别列出）"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Failure  403 {object} ErrorResponse "目录只读或令牌无 write 权限"
// @Security bearerAuth
// @Router   /fs/delete [post]
func (a *API) fsDelete(c *gin.Context) {
	var req DeleteRequest
	if !bind(c, &req) {
		return
	}
	fsys := a.fs(c)
	res := batchResult{Succeeded: []string{}, Failed: []batchFailure{}}
	for _, p := range req.Paths {
		res.add(p, fsys.Remove(p))
	}
	c.JSON(http.StatusOK, res)
}

// @Summary     搜索文件名
// @Description 按子序列模糊匹配文件名，支持中文。
// @Description 可用 path 限定搜索范围、kind 限定类型；结果按相关度排序，并带匹配位置与预览图摘要。
// @Tags     文件
// @Produce  json
// @Param    q query string true "搜索关键字（支持中文；按子序列模糊匹配）"
// @Param    path query string false "仅在该目录（含子目录）下搜索，省略时为全部授权目录" default(/)
// @Param    kind query string false "只返回该类型的条目，省略时不限类型"
// @Param    limit query integer false "最多返回的结果条数，上限 500" default(100)
// @Success  200 {object} SearchResponse "按相关度排序的搜索结果"
// @Failure  401 {object} ErrorResponse "未登录或会话已失效"
// @Security bearerAuth
// @Router   /fs/search [get]
func (a *API) fsSearch(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		fail(c, badRequest("缺少搜索关键字"))
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	kind := c.Query("kind")
	if kind == "all" {
		kind = ""
	}
	resp := a.Search.Search(a.fs(c), c.DefaultQuery("path", "/"), q, kind, limit)
	for i := range resp.Results {
		a.signEntry(&resp.Results[i].Entry)
	}
	c.JSON(http.StatusOK, resp)
}
