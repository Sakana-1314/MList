// Package cdn pre-warms the CDN edge cache with the video files of every
// bucket. The server fetches a signed, non-expiring URL through the public CDN
// domain; Cloudflare answers with a cf-cache-status header that tells whether
// the object was stored on the edge node, and the DNS addresses obtained from
// a DoH JSON endpoint enumerate the edge nodes that get warmed.
package cdn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Sakana-1314/MList/server/internal/config"
	"github.com/Sakana-1314/MList/server/internal/media"
	"github.com/Sakana-1314/MList/server/internal/store"
	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// Signer signs a virtual path at a content version. auth.Service implements it.
type Signer interface {
	CDNSignature(vpath, version string) string
}

// HLSWarmProvider reports the transcoded output that is already on disk.
// media.Service implements it.
type HLSWarmProvider interface {
	HLSWarmTargets() []media.HLSWarmTarget
	HLSVersion(id string) (string, bool)
}

// Version derives the cache-busting version of a file from its size and
// modification time: the URL stays stable while the content does, and changes
// as soon as it changes, so a stale edge copy can never be served under a
// fresh URL.
func Version(size int64, mtime time.Time) string {
	return strconv.FormatInt(size, 36) + "-" + strconv.FormatInt(mtime.UnixNano(), 36)
}

// Cf-cache-status values grouped by meaning. Cloudflare uses a fixed
// vocabulary; treating unknown values conservatively costs at most one extra
// download.
const (
	cacheHit    = "cached"
	cacheMiss   = "miss"
	cacheNever  = "uncacheable"
	cacheAbsent = "unknown"
)

func cacheState(status string) string {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "HIT", "STALE", "REVALIDATED", "UPDATED", "UPDATING":
		return cacheHit
	case "MISS", "EXPIRED":
		return cacheMiss
	case "DYNAMIC", "BYPASS", "NONE":
		return cacheNever
	}
	return cacheAbsent
}

// File record states.
const (
	StatusCached      = "cached"
	StatusUncacheable = "uncacheable"
	StatusFailed      = "failed"
)

var (
	errUncacheable = errors.New("CDN 未缓存该地址")
	errNotCached   = errors.New("回源后仍未命中缓存")
)

// NodeStatus describes one CDN edge address and its warming progress.
//
// @Description CDN 边缘节点状态
type NodeStatus struct {
	Address    string     `json:"address"`               // 节点地址（DoH 解析得到的 A/AAAA 记录）
	Colo       string     `json:"colo,omitempty"`        // Cloudflare 机房代码（取自 cf-ray 后缀）
	Cached     int        `json:"cached"`                // 已确认缓存的视频数
	Failed     int        `json:"failed"`                // 最近一次预热失败的视频数
	LastStatus string     `json:"last_status,omitempty"` // 最近一次响应的 cf-cache-status
	LastTime   *time.Time `json:"last_time,omitempty"`   // 最近一次请求时间
}

// FileStatus is the warm result of a single video.
//
// @Description 单个视频的预热结果
type FileStatus struct {
	Path      string            `json:"path"`            // 视频的虚拟路径
	Size      int64             `json:"size"`            // 文件大小（字节）
	Status    string            `json:"status"`          // 预热结果：cached 已缓存、uncacheable 不可缓存、failed 失败
	Nodes     map[string]string `json:"nodes,omitempty"` // 各节点地址 -> cf-cache-status
	Error     string            `json:"error,omitempty"` // 失败或不可缓存的原因
	CheckedAt time.Time         `json:"checked_at"`      // 本次检查时间
}

// Totals aggregates every video known to the warmer.
//
// @Description 预热统计
type Totals struct {
	Files       int   `json:"files"`        // 已发现的视频文件数
	Cached      int   `json:"cached"`       // 已在所有节点确认缓存
	Uncacheable int   `json:"uncacheable"`  // CDN 明确不缓存（cf-cache-status 为 DYNAMIC/BYPASS）
	Failed      int   `json:"failed"`       // 预热失败
	Pending     int   `json:"pending"`      // 尚未检查
	Skipped     int   `json:"skipped"`      // 超过大小上限而跳过的视频数
	BytesWarmed int64 `json:"bytes_warmed"` // 累计下载并写入 CDN 的字节数
}

// NodeCacheStatus is the edge-cache state of one file on one CDN address.
//
// @Description 单个边缘节点上该文件的缓存状态
type NodeCacheStatus struct {
	Address string `json:"address"`          // 节点地址（DoH 解析的 A/AAAA 记录）
	Colo    string `json:"colo,omitempty"`   // Cloudflare 机房代码（cf-ray 后缀）
	Status  string `json:"status,omitempty"` // cf-cache-status 原值：HIT / MISS / DYNAMIC / BYPASS 等
	Age     int    `json:"age,omitempty"`    // 响应头 Age（秒），HIT 时为缓存已存在的时间
	Error   string `json:"error,omitempty"`  // 请求失败的原因
}

// FileCacheStatus is the CDN cache state of one video.
//
// @Description 单个视频在 CDN 上的缓存状态
type FileCacheStatus struct {
	Enabled bool              `json:"enabled"`          // 服务器是否配置了 CDN 域名
	Domain  string            `json:"domain,omitempty"` // CDN 域名
	URL     string            `json:"url,omitempty"`    // 探测所用的永久签名直链
	Cached  bool              `json:"cached"`           // 是否所有节点都命中缓存
	Nodes   []NodeCacheStatus `json:"nodes"`            // 各节点的缓存状态
}

// FileCacheStatus probes the current edge-cache state of a file with a HEAD
// request through every DoH-resolved address. It never populates the cache:
// HEAD does not make Cloudflare store an object.
func (s *Service) FileCacheStatus(ctx context.Context, vpath, name string, size int64, mtime time.Time) FileCacheStatus {
	st := FileCacheStatus{Nodes: []NodeCacheStatus{}}
	if !s.cfg.Enabled() {
		return st
	}
	u, ok := s.FileURL(vpath, name, size, mtime)
	if !ok {
		return st
	}
	st.Enabled, st.Domain, st.URL = true, s.cfg.Domain, u
	nodes := s.nodesFor(ctx)
	if len(nodes) == 0 {
		nodes = []string{""}
	}
	all := true
	for _, ip := range nodes {
		key := ip
		if key == "" {
			key = "direct"
		}
		n := NodeCacheStatus{Address: key}
		p, _, err := s.probe(ctx, s.clientFor(ip), http.MethodHead, u, false)
		n.Status, n.Colo, n.Age = p.status(), p.colo, p.age
		if err != nil {
			n.Error = err.Error()
			all = false
		} else if cacheState(p.cache) != cacheHit {
			all = false
		}
		st.Nodes = append(st.Nodes, n)
	}
	st.Cached = all
	return st
}

// FileCacheStatusCached reuses a probe made within the last few seconds. The
// media info endpoint is asked for on every video open, and one probe costs a
// HEAD round trip per edge node (about half a second with two nodes), while the
// answer only changes when an object is warmed or evicted.
func (s *Service) FileCacheStatusCached(ctx context.Context, vpath, name string, size int64, mtime time.Time) FileCacheStatus {
	key := Version(size, mtime) + "\x00" + vpath
	if st, ok := s.statusCached(key); ok {
		return st
	}
	st := s.FileCacheStatus(ctx, vpath, name, size, mtime)
	if st.Enabled {
		s.storeStatus(key, st)
	}
	return st
}

const (
	// fileCacheStatusTTL is how long a per-file probe is reused.
	fileCacheStatusTTL = 30 * time.Second
	// fileCacheStatusMax bounds the probe cache.
	fileCacheStatusMax = 512
)

type cachedStatus struct {
	st FileCacheStatus
	at time.Time
}

func (s *Service) statusCached(key string) (FileCacheStatus, bool) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	c, ok := s.statusCache[key]
	if !ok || time.Since(c.at) >= fileCacheStatusTTL {
		return FileCacheStatus{}, false
	}
	return c.st, true
}

func (s *Service) storeStatus(key string, st FileCacheStatus) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	if s.statusCache == nil {
		s.statusCache = make(map[string]cachedStatus, fileCacheStatusMax)
	}
	if len(s.statusCache) >= fileCacheStatusMax {
		for k, c := range s.statusCache {
			if time.Since(c.at) >= fileCacheStatusTTL {
				delete(s.statusCache, k)
			}
		}
		if len(s.statusCache) >= fileCacheStatusMax {
			s.statusCache = make(map[string]cachedStatus, fileCacheStatusMax)
		}
	}
	s.statusCache[key] = cachedStatus{st: st, at: time.Now()}
}

// Status is the admin view of the warmer.
//
// @Description CDN 缓存预热状态
type Status struct {
	Enabled     bool         `json:"enabled"`               // 是否配置了 CDN 域名
	Domain      string       `json:"domain"`                // CDN 域名
	Paths       []string     `json:"paths"`                 // 预热的虚拟路径
	MaxFileMB   int          `json:"max_file_mb"`           // 跳过超过该大小的视频（0 = 不限）
	Schedule    string       `json:"schedule"`              // 定时预热时段（服务器本地时间，例如 01:00-06:00）
	InWindow    bool         `json:"in_window"`             // 当前是否处于预热时段
	NextStart   *time.Time   `json:"next_start,omitempty"`  // 下一次定时预热的开始时间
	Concurrency int          `json:"concurrency"`           // 并发下载数
	DoH         string       `json:"doh"`                   // DoH JSON 接口
	Running     bool         `json:"running"`               // 是否正在预热
	Current     string       `json:"current,omitempty"`     // 当前正在处理的文件
	StartedAt   *time.Time   `json:"started_at,omitempty"`  // 本轮开始时间
	FinishedAt  *time.Time   `json:"finished_at,omitempty"` // 上轮结束时间
	LastError   string       `json:"last_error,omitempty"`  // 上轮错误
	Nodes       []NodeStatus `json:"nodes"`                 // DoH 解析到的边缘节点
	Totals      Totals       `json:"totals"`                // 汇总统计
	Recent      []FileStatus `json:"recent"`                // 最近处理的文件
}

// Service owns the warm-up loop and the persisted per-file state.
type Service struct {
	cfg  config.CDNSettings
	base *url.URL
	sign Signer
	// hls supplies transcoded output to warm (nil disables that part).
	hls HLSWarmProvider
	st  *store.Store
	doh *Resolver
	stt *state
	// sched is the daily window during which automatic passes run.
	sched schedule

	mu         sync.Mutex
	running    bool
	closed     bool
	stop       chan struct{}
	wg         sync.WaitGroup
	started    time.Time
	finished   time.Time
	lastErr    string
	current    string
	bytes      int64
	discovered int
	skipped    int
	done       int
	recent     []FileStatus
	nodes      map[string]*NodeStatus
	clients    map[string]*http.Client
	plain      *http.Client

	// statusCache keeps recent per-file probe results, so opening the same video
	// twice does not re-probe every edge node. Guarded by statusMu.
	statusMu    sync.Mutex
	statusCache map[string]cachedStatus
}

const (
	// recentLimit bounds the per-file results kept for the admin view.
	recentLimit = 100
	// browserUA keeps the requests indistinguishable from a real player.
	browserUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

// New creates the warmer. A configured-but-invalid domain is an error so the
// operator notices a typo at startup; an empty domain simply disables it.
func New(cfg config.CDNSettings, st *store.Store, sign Signer, hls HLSWarmProvider, dataDir string) (*Service, error) {
	// Defensive defaults: the app normalizes the config, but tests and other
	// callers may hand over a zero value.
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 1
	}
	if cfg.TimeoutMinutes <= 0 {
		cfg.TimeoutMinutes = 30
	}
	cfg.Paths = normalizePaths(cfg.Paths)
	s := &Service{
		cfg: cfg, st: st, sign: sign, hls: hls, stop: make(chan struct{}),
		nodes: map[string]*NodeStatus{}, clients: map[string]*http.Client{},
	}
	s.plain = &http.Client{Transport: &http.Transport{
		ForceAttemptHTTP2: true, MaxIdleConnsPerHost: 2, IdleConnTimeout: 90 * time.Second,
	}}
	if !cfg.Enabled() {
		return s, nil
	}
	u, err := url.Parse(cfg.Domain)
	if err != nil || u.Scheme == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("cdn: 无效的域名 %q", cfg.Domain)
	}
	s.base = u
	start, end := cfg.ScheduleWindow()
	s.sched = newSchedule(start, end)
	s.doh = NewResolver(cfg.DoH, cfg.IncludeIPv6)
	s.stt = loadState(filepath.Join(dataDir, "cdn-warm.json"))
	return s, nil
}

// normalizePaths cleans and de-duplicates the configured virtual paths.
func normalizePaths(paths []string) []string {
	if len(paths) == 0 {
		return []string{"/"}
	}
	out := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		p = vfs.CleanPath(p)
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// Enabled reports whether a CDN domain is configured.
func (s *Service) Enabled() bool { return s.cfg.Enabled() }

// FileURL builds the permanent CDN URL of a file. The signature itself never
// expires; the v parameter pins the exact content version, so the URL only
// changes when the file does.
func (s *Service) FileURL(vpath, name string, size int64, mtime time.Time) (string, bool) {
	if !s.cfg.Enabled() {
		return "", false
	}
	version := Version(size, mtime)
	return s.urlFor(vpath, name, version, s.sign.CDNSignature(vpath, version)), true
}

// PlaylistURL builds the permanent signed HLS playlist URL of a session.
func (s *Service) PlaylistURL(id, version, sig string) string {
	if !s.cfg.Enabled() {
		return ""
	}
	u := *s.base
	u.Path = path.Join(strings.TrimRight(s.base.Path, "/"), "api/v1/media/hls", id, "index.m3u8")
	q := url.Values{}
	q.Set("v", version)
	q.Set("s", sig)
	u.RawQuery = q.Encode()
	return u.String()
}

func (s *Service) urlFor(vpath, name, version, sig string) string {
	u := *s.base
	u.Path = path.Join(strings.TrimRight(s.base.Path, "/"), "api/v1/fs/raw")
	u.RawPath = ""
	q := url.Values{}
	q.Set("path", vpath)
	q.Set("v", version)
	q.Set("s", sig)
	u.RawQuery = q.Encode()
	return u.String()
}

// Start launches the scheduled warmer: passes only run inside the configured
// daily window (default 01:00-06:00). A pass is cut at the window end and
// resumes in the next one.
func (s *Service) Start() {
	if !s.cfg.Enabled() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.wg.Go(s.loop)
}

func (s *Service) loop() {
	// Give the HTTP server and its reverse proxy a moment to come up before
	// the CDN tries to reach them.
	if d := time.Duration(s.cfg.StartDelaySeconds) * time.Second; d > 0 {
		if !sleepUntil(time.Now().Add(d), s.stop) {
			return
		}
	}
	for {
		now := time.Now()
		if !s.sched.contains(now) {
			next := s.sched.nextStart(now)
			slog.Info("cdn: 等待预热时段", "schedule", s.cfg.Schedule, "next", next.Format("2006-01-02 15:04"))
			if !sleepUntil(next, s.stop) {
				return
			}
			continue
		}
		// A pass never runs past the end of the window: the deadline cancels
		// the downloads, the state is saved, and the next window resumes.
		ctx, cancel := context.WithDeadline(context.Background(), s.sched.endAt(now))
		s.run(ctx)
		cancel()
		next := s.sched.nextStart(time.Now())
		slog.Info("cdn: 本轮预热结束，等待下一个时段", "schedule", s.cfg.Schedule, "next", next.Format("2006-01-02 15:04"))
		if !sleepUntil(next, s.stop) {
			return
		}
	}
}

// Trigger starts a pass in the background unless one is already running. It
// reports whether a pass was started.
func (s *Service) Trigger() bool {
	if !s.cfg.Enabled() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running || s.closed {
		return false
	}
	// Register with the WaitGroup while holding the lock so Stop cannot start
	// waiting before this goroutine is counted. A manual trigger is an explicit
	// action, so it runs immediately even outside the scheduled window.
	s.wg.Go(func() { s.run(context.Background()) })
	return true
}

// Stop cancels a running pass and waits for the loop to exit.
func (s *Service) Stop() {
	if !s.cfg.Enabled() {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	close(s.stop)
	s.wg.Wait()
	s.saveState()
}

type target struct {
	// Key identifies the URL in the persisted state and the admin view.
	Key  string
	URL  string
	Size int64 // expected Content-Length; 0 when it is not known (HLS output)
}

// run performs one warming pass. A cancelled parent context (the end of the
// scheduled window) stops scheduling new files and cancels the active ones.
func (s *Service) run(parent context.Context) {
	s.mu.Lock()
	if s.running || s.closed {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.started = time.Now()
	s.finished = time.Time{}
	s.current = ""
	s.bytes = 0
	s.done = 0
	s.discovered = 0
	for _, n := range s.nodes {
		n.Cached, n.Failed = 0, 0
	}
	if s.recent == nil {
		s.recent = make([]FileStatus, 0, recentLimit)
	}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.running = false
		s.finished = time.Now()
		s.current = ""
		s.mu.Unlock()
		s.saveState()
	}()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go func() {
		select {
		case <-s.stop:
			cancel()
		case <-ctx.Done():
		}
	}()

	targets, skipped, err := s.collect(ctx)
	if err != nil {
		slog.Error("cdn: 扫描视频失败", "err", err)
		s.mu.Lock()
		s.lastErr = err.Error()
		s.mu.Unlock()
		return
	}
	if s.hls != nil {
		targets = append(targets, s.collectHLS(ctx)...)
	}
	s.mu.Lock()
	s.discovered = len(targets)
	s.skipped = skipped
	s.lastErr = ""
	s.mu.Unlock()
	slog.Info("cdn: 开始预热", "files", len(targets), "skipped_too_large", skipped, "domain", s.cfg.Domain)

	nodes := s.nodesFor(ctx)
	jobs := make(chan target)
	var wg sync.WaitGroup
	for i := 0; i < s.cfg.Concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				if ctx.Err() != nil {
					return
				}
				s.warmFile(ctx, t, nodes)
			}
		}()
	}
	for _, t := range targets {
		select {
		case jobs <- t:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()

	s.mu.Lock()
	done, bytes := s.done, s.bytes
	s.mu.Unlock()
	slog.Info("cdn: 预热完成", "files", done, "of", len(targets), "bytes", bytes, "reason", ctx.Err())
}

// collect walks the configured paths and returns the warmable videos, smallest
// first, so a limited size budget covers as many files as possible. skipped
// counts the videos left out because they exceed MaxFileMB.
//
// The directories are walked directly instead of through vfs.List: listing an
// entry computes its preview digest, which reads file content, and doing that
// for a whole library costs gigabytes of I/O for a metadata-only scan.
func (s *Service) collect(ctx context.Context) ([]target, int, error) {
	bs, err := s.st.ListBuckets()
	if err != nil {
		return nil, 0, err
	}
	type walkRoot struct {
		root string // active local directory of the bucket
		name string // bucket name, i.e. the first virtual path segment
		rel  string // sub directory inside the bucket ("" = whole bucket)
	}
	roots := make([]walkRoot, 0, len(bs))
	byName := map[string]string{}
	for _, b := range bs {
		if len(b.Paths) == 0 {
			continue
		}
		root, _ := store.Mount{Path: b.Paths[0], Mirrors: b.Paths[1:]}.Active()
		byName[b.Name] = root
		roots = append(roots, walkRoot{root: root, name: b.Name})
	}
	var walks []walkRoot
	for _, vp := range s.cfg.Paths {
		if vp == "/" {
			walks = append(walks, roots...)
			continue
		}
		name, rel, _ := strings.Cut(strings.TrimPrefix(vp, "/"), "/")
		if root, ok := byName[name]; ok {
			walks = append(walks, walkRoot{root: root, name: name, rel: rel})
		}
	}

	maxBytes := int64(s.cfg.MaxFileMB) << 20
	seen := map[string]int{}    // real path -> index in out; nested buckets overlap
	rootLen := map[string]int{} // real path -> length of the bucket root
	skipped := 0
	var out []target
	for _, w := range walks {
		if ctx.Err() != nil {
			break
		}
		filepath.WalkDir(filepath.Join(w.root, filepath.FromSlash(w.rel)), func(p string, de fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if de != nil && de.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if ctx.Err() != nil {
				return fs.SkipAll
			}
			name := de.Name()
			if de.IsDir() {
				if skipDir(name) {
					return fs.SkipDir
				}
				return nil
			}
			if de.Type()&fs.ModeSymlink != 0 || strings.HasPrefix(name, vfs.TempPrefix) {
				return nil
			}
			if vfs.KindOf(name, false) != vfs.KindVideo {
				return nil
			}
			fi, err := de.Info()
			if err != nil || fi.Size() <= 0 {
				return nil
			}
			if maxBytes > 0 && fi.Size() > maxBytes {
				skipped++
				return nil
			}
			rel, err := filepath.Rel(w.root, p)
			if err != nil {
				return nil
			}
			vp := path.Join("/", w.name, filepath.ToSlash(rel))
			version := Version(fi.Size(), fi.ModTime())
			t := target{
				Key:  vp,
				URL:  s.urlFor(vp, name, version, s.sign.CDNSignature(vp, version)),
				Size: fi.Size(),
			}
			idx, dup := seen[p]
			if !dup {
				seen[p] = len(out)
				rootLen[p] = len(w.root)
				out = append(out, t)
				return nil
			}
			// Prefer the more specific bucket: its virtual path is the one its
			// own users browse, and therefore the one their players request.
			if len(w.root) > rootLen[p] {
				out[idx] = t
				rootLen[p] = len(w.root)
			}
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Size < out[j].Size })
	return out, skipped, nil
}

// collectHLS lists the transcoded output already on disk (segments produced by
// earlier playback) so it is pushed to the edge as well. Warming never encodes
// anything: it only uploads output that already exists.
func (s *Service) collectHLS(ctx context.Context) []target {
	if s.hls == nil {
		return nil
	}
	var out []target
	for _, tw := range s.hls.HLSWarmTargets() {
		if ctx.Err() != nil {
			break
		}
		version, ok := s.hls.HLSVersion(tw.ID)
		if !ok {
			continue
		}
		// The playlist is small but caches the whole ladder's entry point.
		plURL := s.PlaylistURL(tw.ID, version, s.sign.CDNSignature(media.HLSPlaylistPath(tw.ID), version))
		u, err := url.Parse(plURL)
		if err != nil {
			continue
		}
		out = append(out, target{Key: "hls:" + tw.ID + "/index.m3u8", URL: plURL})
		for _, seg := range tw.Segments {
			su := *s.base
			su.Path = path.Join(strings.TrimRight(s.base.Path, "/"), "api/v1/media/hls", tw.ID, strconv.Itoa(seg.Index)+".ts")
			su.RawQuery = u.RawQuery
			out = append(out, target{Key: "hls:" + tw.ID + "/" + strconv.Itoa(seg.Index) + ".ts", URL: su.String(), Size: seg.Size})
		}
	}
	return out
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "@eaDir": true, ".Trashes": true, ".Spotlight-V100": true,
	".fseventsd": true, ".TemporaryItems": true, "lost+found": true, "#recycle": true,
	"$RECYCLE.BIN": true, "System Volume Information": true,
}

func skipDir(name string) bool { return skipDirs[name] || strings.HasPrefix(name, vfs.TempPrefix) }

// nodesFor resolves the CDN domain through DoH. An empty result means warming
// through the normal resolver only.
func (s *Service) nodesFor(ctx context.Context) []string {
	if s.doh == nil {
		return nil
	}
	host := s.base.Hostname()
	ips, err := s.doh.Lookup(ctx, host)
	if err != nil {
		slog.Warn("cdn: DoH 解析失败，仅按系统解析预热", "host", host, "err", err)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(ips))
	for _, ip := range ips {
		a := ip.String()
		out = append(out, a)
		if s.nodes[a] == nil {
			s.nodes[a] = &NodeStatus{Address: a}
		}
	}
	return out
}

func (s *Service) warmFile(ctx context.Context, t target, nodes []string) {
	u := t.URL
	if len(nodes) == 0 {
		nodes = []string{""}
	}
	s.mu.Lock()
	s.current = t.Key
	s.mu.Unlock()

	fctx, cancel := context.WithTimeout(ctx, time.Duration(s.cfg.TimeoutMinutes)*time.Minute)
	defer cancel()

	res := make(map[string]string, len(nodes))
	var errs []string
	var bytes int64
	uncacheable := 0
	for _, ip := range nodes {
		r, err := s.warmNode(fctx, s.clientFor(ip), u, t.Size)
		bytes += r.bytes
		key := ip
		if key == "" {
			key = "direct"
		}
		res[key] = strings.ToUpper(r.status)
		if err != nil {
			if errors.Is(err, errUncacheable) {
				uncacheable++
			}
			errs = append(errs, key+": "+err.Error())
		}
		s.noteNode(ip, r, err)
		if fctx.Err() != nil {
			break
		}
	}

	st := StatusCached
	switch {
	case len(errs) == 0 && uncacheable == 0:
	case uncacheable == len(nodes):
		st = StatusUncacheable
	default:
		st = StatusFailed
	}
	rec := fileRecord{Size: t.Size, Status: st, Nodes: res, CheckedAt: time.Now()}
	if st != StatusCached {
		rec.Error = strings.Join(errs, "; ")
	}
	s.stt.put(t.Key, rec)

	s.mu.Lock()
	s.bytes += bytes
	s.done++
	s.recent = append([]FileStatus{{
		Path: t.Key, Size: t.Size, Status: st, Nodes: res, Error: rec.Error, CheckedAt: rec.CheckedAt,
	}}, s.recent...)
	if len(s.recent) > recentLimit {
		s.recent = s.recent[:recentLimit]
	}
	done, total := s.done, s.bytes
	s.mu.Unlock()

	if st == StatusCached {
		slog.Debug("cdn: 已缓存", "path", t.Key, "nodes", len(nodes), "bytes", bytes)
	} else {
		slog.Warn("cdn: 预热未完成", "path", t.Key, "status", st, "nodes", res, "err", rec.Error)
	}
	if done%50 == 0 {
		slog.Info("cdn: 预热进度", "done", done, "bytes", total)
	}
}

func (s *Service) noteNode(ip string, r nodeResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ip
	if key == "" {
		key = "direct"
	}
	n := s.nodes[key]
	if n == nil {
		n = &NodeStatus{Address: key}
		s.nodes[key] = n
	}
	now := time.Now()
	n.LastTime = &now
	if r.status != "" {
		n.LastStatus = strings.ToUpper(r.status)
	}
	if r.colo != "" {
		n.Colo = r.colo
	}
	if err == nil && cacheState(r.status) == cacheHit {
		n.Cached++
	} else if err != nil {
		n.Failed++
	}
}

type nodeResult struct {
	status string
	colo   string
	bytes  int64
}

// warmNode makes one edge address cache the object and confirms the result.
func (s *Service) warmNode(ctx context.Context, client *http.Client, u string, size int64) (nodeResult, error) {
	p, _, err := s.probe(ctx, client, http.MethodHead, u, false)
	if err == nil {
		switch cacheState(p.cache) {
		case cacheHit:
			return nodeResult{status: p.cache, colo: p.colo}, nil
		case cacheNever:
			return nodeResult{status: p.cache, colo: p.colo}, errUncacheable
		}
	} else if ctx.Err() != nil {
		return nodeResult{}, ctx.Err()
	}
	// A miss (or an unsupported HEAD) needs a full GET: Cloudflare stores an
	// object only after the complete response has been streamed through it.
	p, n, err := s.probe(ctx, client, http.MethodGet, u, true)
	res := nodeResult{status: p.status(), colo: p.colo, bytes: n}
	if err != nil {
		// The edge may have stored the complete object even when our copy of
		// the stream was cut; confirm before reporting a failure.
		if vp, _, verr := s.probe(ctx, client, http.MethodHead, u, false); verr == nil && s.cached(vp, size) {
			res.status = vp.status()
			if vp.colo != "" {
				res.colo = vp.colo
			}
			return res, nil
		}
		return res, err
	}
	if p.code != http.StatusOK {
		return res, fmt.Errorf("HTTP %d", p.code)
	}
	if p.cache == "" {
		// Not served by Cloudflare (no cf-cache-status): the object was
		// fetched through the CDN, which is all another CDN needs.
		return res, nil
	}
	if cacheState(p.cache) == cacheNever {
		return res, errUncacheable
	}
	// Confirm the edge now answers from its cache instead of the origin.
	vp, _, verr := s.probe(ctx, client, http.MethodHead, u, false)
	if verr != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("验证缓存失败: %w", verr)
	}
	res.status = vp.status()
	if vp.colo != "" {
		res.colo = vp.colo
	}
	if !s.cached(vp, size) {
		return res, errNotCached
	}
	return res, nil
}

// cached reports whether p is a verified edge-cache hit holding the whole
// object: the length must match when it is known.
func (s *Service) cached(p *response, size int64) bool {
	if cacheState(p.cache) != cacheHit {
		return false
	}
	return size <= 0 || p.length <= 0 || p.length == size
}

type response struct {
	code   int
	cache  string
	colo   string
	length int64
	age    int
}

func (p *response) status() string { return strings.ToUpper(p.cache) }

func (s *Service) probe(ctx context.Context, client *http.Client, method, u string, drain bool) (*response, int64, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return &response{}, 0, err
	}
	// Look like the media player a real viewer would use.
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return &response{}, 0, err
	}
	defer resp.Body.Close()
	age, _ := strconv.Atoi(strings.TrimSpace(resp.Header.Get("age")))
	p := &response{
		code:   resp.StatusCode,
		cache:  strings.TrimSpace(resp.Header.Get("cf-cache-status")),
		colo:   coloOf(resp.Header.Get("cf-ray")),
		length: resp.ContentLength,
		age:    age,
	}
	if !drain {
		return p, 0, nil
	}
	n, err := io.Copy(io.Discard, resp.Body)
	return p, n, err
}

// coloOf extracts the datacenter code from a cf-ray header (…-AMS).
func coloOf(ray string) string {
	if i := strings.LastIndexByte(ray, '-'); i >= 0 {
		return strings.TrimSpace(ray[i+1:])
	}
	return ""
}

// clientFor returns an HTTP client that reaches the domain through ip while
// keeping the Host header and TLS SNI of the domain. ip "" uses normal DNS.
func (s *Service) clientFor(ip string) *http.Client {
	if ip == "" || s.base.Scheme != "https" {
		return s.plain
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.clients[ip]; c != nil {
		return c
	}
	port := s.base.Port()
	if port == "" {
		port = "443"
	}
	addr := net.JoinHostPort(ip, port)
	d := &net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}
	c := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 15 * time.Second,
		IdleConnTimeout:     90 * time.Second,
	}}
	s.clients[ip] = c
	return c
}

// Status assembles the admin view.
func (s *Service) Status() Status {
	st := Status{
		Enabled: s.cfg.Enabled(), Domain: s.cfg.Domain, Paths: s.cfg.Paths,
		MaxFileMB: s.cfg.MaxFileMB, Schedule: s.cfg.Schedule,
		Concurrency: s.cfg.Concurrency, DoH: s.cfg.DoH,
		Recent: []FileStatus{}, Nodes: []NodeStatus{},
	}
	now := time.Now()
	st.InWindow = s.sched.contains(now)
	next := s.sched.nextStart(now)
	st.NextStart = &next
	s.mu.Lock()
	st.Running = s.running
	st.Current = s.current
	if !s.started.IsZero() {
		t := s.started
		st.StartedAt = &t
	}
	if !s.finished.IsZero() {
		t := s.finished
		st.FinishedAt = &t
	}
	st.LastError = s.lastErr
	st.Totals.BytesWarmed = s.bytes
	st.Totals.Skipped = s.skipped
	skipped := s.skipped
	st.Recent = append(st.Recent, s.recent...)
	for _, n := range s.nodes {
		st.Nodes = append(st.Nodes, *n)
	}
	s.mu.Unlock()
	sort.Slice(st.Nodes, func(i, j int) bool { return st.Nodes[i].Address < st.Nodes[j].Address })
	if s.stt != nil {
		st.Totals = s.stt.totals(st.Totals.BytesWarmed)
		st.Totals.Skipped = skipped
	}
	return st
}

func (s *Service) saveState() {
	if s.stt == nil {
		return
	}
	if err := s.stt.save(); err != nil {
		slog.Warn("cdn: 保存预热状态失败", "err", err)
	}
}
