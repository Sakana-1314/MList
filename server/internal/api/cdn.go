package api

import (
	"fmt"
	"mime"
	"net/http"
	"path"

	"github.com/gin-gonic/gin"

	"github.com/Sakana-1314/MList/server/internal/cdn"
	"github.com/Sakana-1314/MList/server/internal/store"
	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// cdnFS builds a read-only filesystem over every bucket. The CDN route is
// public but only reachable with a server-issued signature, so it is not tied
// to one user's grants: the signature is the capability. Every bucket is
// mounted under its name, which is exactly the virtual path a user with that
// grant sees.
func (a *API) cdnFS() (*vfs.FS, error) {
	bs, err := a.Store.ListBuckets()
	if err != nil {
		return nil, err
	}
	mounts := make([]store.Mount, 0, len(bs))
	for _, b := range bs {
		if len(b.Paths) == 0 {
			continue
		}
		mounts = append(mounts, store.Mount{
			BucketID: b.ID, Name: b.Name, Path: b.Paths[0], Mirrors: b.Paths[1:],
		})
	}
	return vfs.New(mounts, true, nil), nil
}

// @Summary     读取 CDN 视频直链
// @Description 公开接口，无需登录。凭服务端签发的固定签名读取视频文件，供 CDN 回源与缓存；
// @Description 签名不包含时间戳、永久有效，但绑定文件内容版本（大小与修改时间），文件变化后 URL 随之改变。
// @Description 响应带 Cache-Control: public 与长 max-age，Cloudflare 会按 URL 末段的扩展名缓存整个对象；
// @Description 支持 Range 请求，播放器拖动进度时由边缘节点直接返回部分内容。
// @Tags     媒体
// @Param    name path string true "文件名，仅用于让 CDN 按扩展名缓存，服务端只使用 path 参数"
// @Param    path query string true "视频文件的虚拟路径（桶名/相对路径）"
// @Param    v query string true "内容版本，由文件大小与修改时间生成"
// @Param    s query string true "服务端对路径与版本的签名"
// @Success  200 {string} binary "完整的视频文件内容"
// @Success  206 {string} binary "Range 请求命中的部分内容"
// @Failure  403 {object} ErrorResponse "签名无效，或文件已变化（版本不匹配）"
// @Failure  404 {object} ErrorResponse "CDN 未配置，或文件不存在"
// @Router   /cdn/raw/{name} [get]
func (a *API) cdnRaw(c *gin.Context) {
	if a.CDN == nil || !a.CDN.Enabled() {
		c.AbortWithStatusJSON(http.StatusNotFound, ErrorResponse{Error: "CDN 未启用"})
		return
	}
	vp := vfs.CleanPath(c.Query("path"))
	version, sig := c.Query("v"), c.Query("s")
	// Verify the capability before touching the filesystem so invalid
	// signatures cannot be used to probe which paths exist.
	if !a.Auth.VerifyCDNSignature(vp, version, sig) {
		c.AbortWithStatusJSON(http.StatusForbidden, ErrorResponse{Error: "签名无效"})
		return
	}
	if vfs.KindOf(path.Base(vp), false) != vfs.KindVideo {
		c.AbortWithStatusJSON(http.StatusNotFound, ErrorResponse{Error: "不是视频文件"})
		return
	}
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
	// Public and long-lived: this is what makes Cloudflare store the object
	// on its edge nodes instead of passing every request to the origin.
	h.Set("Cache-Control", "public, max-age=31536000, immutable")
	h.Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": fi.Name()}))
	h.Set("X-Robots-Tag", "noindex, nofollow")
	h.Set("ETag", fmt.Sprintf("%q", version))
	http.ServeContent(c.Writer, c.Request, "", fi.ModTime(), f)
}

// @Summary     获取 CDN 预热状态
// @Description 返回 CDN 域名、预热范围、DoH 解析到的边缘节点、各文件的缓存结果与最近进度。需要管理员权限。
// @Tags     管理
// @Produce  json
// @Success  200 {object} CDNStatus "CDN 预热状态"
// @Failure  403 {object} ErrorResponse "需要管理员权限"
// @Security bearerAuth
// @Router   /admin/cdn [get]
func (a *API) adminCDNStatus(c *gin.Context) {
	var st cdn.Status
	if a.CDN != nil {
		st = a.CDN.Status()
	}
	c.JSON(http.StatusOK, st)
}

// @Summary     立即预热 CDN
// @Description 在后台开始一轮视频预热，接口立即返回；已有任务在运行时 started 为 false。需要管理员权限。
// @Tags     管理
// @Produce  json
// @Success  200 {object} CDNWarmResponse "是否已开始"
// @Failure  400 {object} ErrorResponse "未配置 CDN 域名"
// @Failure  403 {object} ErrorResponse "需要管理员权限"
// @Security bearerAuth
// @Router   /admin/cdn/warm [post]
func (a *API) adminCDNWarm(c *gin.Context) {
	if a.CDN == nil || !a.CDN.Enabled() {
		fail(c, badRequest("未配置 CDN 域名"))
		return
	}
	c.JSON(http.StatusOK, CDNWarmResponse{Started: a.CDN.Trigger()})
}
