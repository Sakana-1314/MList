package cdn

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Sakana-1314/MList/server/internal/config"
	"github.com/Sakana-1314/MList/server/internal/media"
	"github.com/Sakana-1314/MList/server/internal/store"
)

type staticSigner struct{}

func (staticSigner) CDNSignature(vpath, version string) string { return "sig-" + version }

func TestVersion(t *testing.T) {
	v := Version(1234, time.Unix(1700000000, 0))
	if v != Version(1234, time.Unix(1700000000, 0)) {
		t.Fatal("version is not stable")
	}
	if v == Version(1235, time.Unix(1700000000, 0)) {
		t.Fatal("version ignores the size")
	}
	if v == Version(1234, time.Unix(1700000001, 0)) {
		t.Fatal("version ignores the mtime")
	}
}

// fakeEdge behaves like a Cloudflare edge: HEAD reports the cache state
// without populating it, GET stores the object and reports a miss, and the
// following requests report hits.
type fakeEdge struct {
	mu        sync.Mutex
	cached    map[string]bool
	getCalls  int32
	headCalls int32
	dynamic   bool
	lastPath  string
	lastQuery string
	colo      string
	age       int
}

func (f *fakeEdge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.URL.Path + "?" + r.URL.RawQuery
	if r.Method == http.MethodHead {
		atomic.AddInt32(&f.headCalls, 1)
	} else if r.Method == http.MethodGet {
		atomic.AddInt32(&f.getCalls, 1)
		f.lastPath = r.URL.Path
		f.lastQuery = r.URL.RawQuery
	}
	switch {
	case f.dynamic:
		w.Header().Set("cf-cache-status", "DYNAMIC")
		w.WriteHeader(http.StatusOK)
		return
	case f.cached[key]:
		w.Header().Set("cf-cache-status", "HIT")
		w.Header().Set("cf-ray", "abc123"+f.colo)
		if f.age > 0 {
			w.Header().Set("Age", fmt.Sprint(f.age))
		}
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			fmt.Fprint(w, "video-bytes")
		}
	default:
		w.Header().Set("cf-cache-status", "MISS")
		if r.Method == http.MethodGet {
			f.cached[key] = true
			fmt.Fprint(w, "video-bytes")
		}
	}
}

func newWarmTest(t *testing.T) (*Service, *fakeEdge, *httptest.Server) {
	t.Helper()
	edge := &fakeEdge{cached: map[string]bool{}, colo: "-AMS"}
	srv := httptest.NewServer(edge)
	t.Cleanup(srv.Close)
	cfg := config.CDNSettings{Domain: srv.URL, Concurrency: 1, TimeoutMinutes: 1}
	svc, err := New(cfg, nil, staticSigner{}, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	return svc, edge, srv
}

func fileTarget(t *testing.T, svc *Service, name string, body string) target {
	t.Helper()
	vp := "/bucket/" + name
	version := Version(int64(len(body)), time.Unix(1700000000, 0))
	return target{
		Key:  vp,
		URL:  svc.urlFor(vp, name, version, staticSigner{}.CDNSignature(vp, version)),
		Size: int64(len(body)),
	}
}

func TestWarmFileStoresAndVerifies(t *testing.T) {
	svc, edge, _ := newWarmTest(t)
	target := fileTarget(t, svc, "movie.mkv", "video-bytes")

	svc.warmFile(context.Background(), target, nil)

	rec := svc.stt.get(target.Key)
	if rec.Status != StatusCached {
		t.Fatalf("record status = %q (%s)", rec.Status, rec.Error)
	}
	if got := rec.Nodes["direct"]; got != "HIT" {
		t.Fatalf("node status = %q", got)
	}
	if edge.lastPath != "/api/v1/fs/raw" {
		t.Fatalf("warmed path = %q", edge.lastPath)
	}
	if !strings.Contains(edge.lastQuery, "path=%2Fbucket%2Fmovie.mkv") {
		t.Fatalf("warmed URL lacks the virtual path: %q", edge.lastQuery)
	}
	if !strings.Contains(edge.lastQuery, "v=b-") || !strings.Contains(edge.lastQuery, "s=sig-") {
		t.Fatalf("warmed URL lacks version/signature: %q", edge.lastQuery)
	}

	// A second pass finds the HIT and must not download the body again.
	before := atomic.LoadInt32(&edge.getCalls)
	svc.warmFile(context.Background(), target, nil)
	if after := atomic.LoadInt32(&edge.getCalls); after != before {
		t.Fatalf("cached file downloaded again: %d -> %d", before, after)
	}
}

// TestFileCacheStatus covers the per-file cache state shown by the UI: HEAD
// reports the state of every edge without warming anything.
func TestFileCacheStatus(t *testing.T) {
	svc, edge, _ := newWarmTest(t)
	vp, name := "/bucket/movie.mkv", "movie.mkv"
	size, mtime := int64(len("video-bytes")), time.Unix(1700000000, 0)

	// Nothing was fetched yet: every node reports a miss.
	st := svc.FileCacheStatus(context.Background(), vp, name, size, mtime)
	if !st.Enabled || st.Cached || len(st.Nodes) != 1 {
		t.Fatalf("status before warming = %+v", st)
	}
	if st.Nodes[0].Status != "MISS" {
		t.Fatalf("node status = %q", st.Nodes[0].Status)
	}
	if n := atomic.LoadInt32(&edge.getCalls); n != 0 {
		t.Fatalf("cache status warmed the object: %d GETs", n)
	}

	// After the warmer fetched it, the same probe reports a hit with its age.
	svc.warmFile(context.Background(), fileTarget(t, svc, name, "video-bytes"), nil)
	edge.mu.Lock()
	edge.age = 42
	edge.mu.Unlock()
	st = svc.FileCacheStatus(context.Background(), vp, name, size, mtime)
	if !st.Cached || len(st.Nodes) != 1 {
		t.Fatalf("status after warming = %+v", st)
	}
	n := st.Nodes[0]
	if n.Status != "HIT" || n.Colo != "AMS" || n.Age != 42 {
		t.Fatalf("node = %+v", n)
	}
	if st.Domain == "" || st.URL == "" {
		t.Fatalf("status lacks domain/url: %+v", st)
	}
}

// The media info endpoint asks for the edge-cache state on every video open; a
// probe made within the TTL must not hit the edge again, and a new content
// version must be probed.
func TestFileCacheStatusCached(t *testing.T) {
	svc, edge, _ := newWarmTest(t)
	vp, name := "/bucket/movie.mkv", "movie.mkv"
	size, mtime := int64(len("video-bytes")), time.Unix(1700000000, 0)

	before := atomic.LoadInt32(&edge.headCalls)
	first := svc.FileCacheStatusCached(context.Background(), vp, name, size, mtime)
	second := svc.FileCacheStatusCached(context.Background(), vp, name, size, mtime)
	if got := atomic.LoadInt32(&edge.headCalls) - before; got != 1 {
		t.Fatalf("edge probed %d times for two calls, want 1", got)
	}
	if len(first.Nodes) != len(second.Nodes) || first.Nodes[0].Status != second.Nodes[0].Status {
		t.Fatalf("cached answer differs:\n%+v\n%+v", first, second)
	}

	// A different content version is a different object for the CDN.
	svc.FileCacheStatusCached(context.Background(), vp, name, size+1, mtime)
	if got := atomic.LoadInt32(&edge.headCalls) - before; got != 2 {
		t.Fatalf("edge probed %d times after a version change, want 2", got)
	}
}

// A CDN that does not cache the file reports it instead of pretending it is
// merely cold.
func TestFileCacheStatusUncacheable(t *testing.T) {
	svc, edge, _ := newWarmTest(t)
	edge.dynamic = true
	st := svc.FileCacheStatus(context.Background(), "/bucket/movie.mkv", "movie.mkv", 11, time.Unix(1700000000, 0))
	if st.Cached || len(st.Nodes) != 1 || st.Nodes[0].Status != "DYNAMIC" {
		t.Fatalf("status = %+v", st)
	}
}

func TestFileCacheStatusDisabled(t *testing.T) {
	svc, err := New(config.CDNSettings{}, nil, staticSigner{}, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	st := svc.FileCacheStatus(context.Background(), "/bucket/movie.mkv", "movie.mkv", 11, time.Unix(1700000000, 0))
	if st.Enabled {
		t.Fatalf("status = %+v", st)
	}
}

func TestWarmFileUncacheable(t *testing.T) {
	svc, edge, _ := newWarmTest(t)
	edge.dynamic = true
	target := fileTarget(t, svc, "movie.mkv", "video-bytes")
	svc.warmFile(context.Background(), target, nil)
	rec := svc.stt.get(target.Key)
	if rec.Status != StatusUncacheable {
		t.Fatalf("record status = %q, want uncacheable", rec.Status)
	}
	if rec.Nodes["direct"] != "DYNAMIC" {
		t.Fatalf("node status = %q", rec.Nodes["direct"])
	}
}

func TestStatusTotalsAndPersistence(t *testing.T) {
	svc, _, _ := newWarmTest(t)
	svc.warmFile(context.Background(), fileTarget(t, svc, "a.mkv", "video-bytes"), nil)
	st := svc.Status()
	if !st.Enabled || st.Totals.Cached != 1 || st.Recent[0].Path != "/bucket/a.mkv" {
		t.Fatalf("status = %+v", st)
	}
	if len(st.Nodes) != 1 || st.Nodes[0].Address != "direct" || st.Nodes[0].Cached != 1 {
		t.Fatalf("nodes = %+v", st.Nodes)
	}
	if err := svc.stt.save(); err != nil {
		t.Fatal(err)
	}
	// Reload from disk: the warm record survives a restart.
	reloaded := loadState(svc.stt.path)
	if got := reloaded.get("/bucket/a.mkv"); got.Status != StatusCached {
		t.Fatalf("reloaded record = %+v", got)
	}
}

func TestResolverUsesDoHJSON(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Accept"); got != "application/dns-json" {
			t.Errorf("Accept = %q", got)
		}
		name, qtype := r.URL.Query().Get("name"), r.URL.Query().Get("type")
		queries = append(queries, name+"/"+qtype)
		switch {
		case name == "cdn.example.com" && qtype == "A":
			fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"cdn.example.com.","type":1,"TTL":120,"data":"203.0.113.7"},{"name":"cdn.example.com.","type":1,"TTL":120,"data":"203.0.113.8"}]}`)
		case name == "cdn.example.com" && qtype == "AAAA":
			fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"cdn.example.com.","type":28,"TTL":120,"data":"2001:db8::1"}]}`)
		default:
			fmt.Fprint(w, `{"Status":0}`)
		}
	}))
	defer srv.Close()
	r := NewResolver(srv.URL, false)
	ips, err := r.Lookup(context.Background(), "cdn.example.com")
	if err != nil || len(ips) != 2 || ips[0].String() != "203.0.113.7" || ips[1].String() != "203.0.113.8" {
		t.Fatalf("Lookup = %v, %v", ips, err)
	}
	if len(queries) != 1 {
		t.Fatalf("queries = %v (IPv6 must stay off)", queries)
	}
	// A second lookup is served from the TTL cache.
	if _, err := r.Lookup(context.Background(), "cdn.example.com"); err != nil {
		t.Fatal(err)
	}
	if len(queries) != 1 {
		t.Fatalf("queries = %v (second lookup hit the network)", queries)
	}

	r6 := NewResolver(srv.URL, true)
	ips, err = r6.Lookup(context.Background(), "cdn.example.com")
	if err != nil || len(ips) != 3 || !ips[2].Is6() {
		t.Fatalf("v6 Lookup = %v, %v", ips, err)
	}
}

func TestColoOf(t *testing.T) {
	if got := coloOf("a63b6a343e99d8cc-AMS"); got != "AMS" {
		t.Fatalf("coloOf = %q", got)
	}
	if got := coloOf(""); got != "" {
		t.Fatalf("coloOf empty = %q", got)
	}
}

func TestCollectDedupesNestedBuckets(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	disk := filepath.Join(dir, "disk")
	course := filepath.Join(disk, "course")
	if err := os.MkdirAll(filepath.Join(course, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(p string, n int) {
		if err := os.WriteFile(p, bytes.Repeat([]byte("x"), n), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(course, "a.mp4"), 10)
	write(filepath.Join(course, "sub", "b.mkv"), 20)
	write(filepath.Join(disk, "root.mp4"), 30)
	write(filepath.Join(disk, "big.mp4"), 2<<20)
	write(filepath.Join(disk, "note.txt"), 10)

	for _, b := range []*store.Bucket{
		{Name: "磁盘", Paths: []string{disk}},
		{Name: "课程", Paths: []string{course}},
	} {
		if err := st.CreateBucket(b); err != nil {
			t.Fatal(err)
		}
	}

	svc, err := New(config.CDNSettings{
		Domain: "https://cdn.example.com", MaxFileMB: 1, Concurrency: 1, TimeoutMinutes: 1,
	}, st, staticSigner{}, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	targets, skipped, err := svc.collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 1 {
		t.Fatalf("skipped = %d, want 1 (big.mp4)", skipped)
	}
	got := map[string]int64{}
	for _, tg := range targets {
		got[tg.Key] = tg.Size
	}
	want := map[string]int64{
		"/课程/a.mp4":     10, // nested bucket wins over /磁盘/course/a.mp4
		"/课程/sub/b.mkv": 20,
		"/磁盘/root.mp4":  30,
	}
	if len(got) != len(want) {
		t.Fatalf("targets = %+v, want %+v", got, want)
	}
	for p, size := range want {
		if got[p] != size {
			t.Fatalf("targets = %+v, want %+v", got, want)
		}
	}
}

// fakeHLS provides a transcoded session with two produced segments.
type fakeHLS struct {
	version string
	targets []media.HLSWarmTarget
}

func (f *fakeHLS) HLSWarmTargets() []media.HLSWarmTarget { return f.targets }
func (f *fakeHLS) HLSVersion(string) (string, bool)      { return f.version, true }

func TestCollectHLSIncludesPlaylistAndSegments(t *testing.T) {
	edge := &fakeEdge{cached: map[string]bool{}}
	srv := httptest.NewServer(edge)
	t.Cleanup(srv.Close)
	hls := &fakeHLS{version: "h5-6", targets: []media.HLSWarmTarget{{
		ID: "0123456789abcdef01234567", VPath: "/bucket/movie.mkv",
		Segments: []media.HLSSegment{{Index: 0, Size: 11}, {Index: 1, Size: 12}},
	}}}
	svc, err := New(config.CDNSettings{Domain: srv.URL, Concurrency: 1, TimeoutMinutes: 1}, nil, staticSigner{}, hls, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	targets := svc.collectHLS(context.Background())
	if len(targets) != 3 {
		t.Fatalf("targets = %+v", targets)
	}
	for _, tg := range targets {
		if !strings.Contains(tg.URL, "/api/v1/media/hls/0123456789abcdef01234567/") {
			t.Fatalf("url = %q", tg.URL)
		}
		if !strings.Contains(tg.URL, "v=h5-6") || !strings.Contains(tg.URL, "s=sig-") {
			t.Fatalf("url lacks signed query: %q", tg.URL)
		}
	}
	if targets[1].Key != "hls:0123456789abcdef01234567/0.ts" || targets[1].Size != 11 {
		t.Fatalf("segment target = %+v", targets[1])
	}
}
