package api

import (
	"net/http"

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
