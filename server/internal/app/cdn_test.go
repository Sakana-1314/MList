package app

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Sakana-1314/MList/server/internal/config"
	"github.com/Sakana-1314/MList/server/internal/media"
)

// TestCDNRawRoute covers the permanent signed URL handed out for videos: it
// lives on the normal raw-file route (the whole site is served through the
// CDN), needs no credentials, and is publicly cacheable.
func TestCDNRawRoute(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.CDN.Domain = "https://cdn.example.test" })
	alice := e.alice()
	body := "fake video bytes"
	writeFile(t, filepath.Join(e.ro, "clip.mkv"), body)

	rec := e.do("GET", "/api/v1/fs/list?path="+q("/只读"), alice, nil)
	expect(t, rec, 200)
	list := decode[struct {
		Entries []struct {
			Name   string `json:"name"`
			Kind   string `json:"kind"`
			CDNURL string `json:"cdn_url"`
		} `json:"entries"`
	}](t, rec)
	cdnURL := ""
	for _, en := range list.Entries {
		if en.Name == "clip.mkv" {
			if en.Kind != "video" {
				t.Fatalf("clip.mkv kind = %q", en.Kind)
			}
			cdnURL = en.CDNURL
		}
	}
	if !strings.HasPrefix(cdnURL, "https://cdn.example.test/api/v1/fs/raw?") {
		t.Fatalf("cdn_url = %q", cdnURL)
	}
	u, err := url.Parse(cdnURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u.RawQuery, "path=%2F%E5%8F%AA%E8%AF%BB%2Fclip.mkv") {
		t.Fatalf("cdn_url path = %q", u.RawQuery)
	}

	// The URL is fetched without any credential: the signature is the
	// credential, and the response must allow the edge cache to store it.
	rec = e.do("GET", u.RequestURI(), "", nil)
	expect(t, rec, 200)
	if rec.Body.String() != body {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "public") || !strings.Contains(cc, "max-age") {
		t.Fatalf("Cache-Control = %q, the CDN would not cache this", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "video") {
		t.Fatalf("Content-Type = %q", ct)
	}
	// The real file name comes from the header, not the URL.
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "clip.mkv") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	// Range requests are served from the same immutable URL.
	rec = e.do("GET", u.RequestURI(), "", nil, withHeader("Range", "bytes=0-3"))
	expect(t, rec, 206)
	if rec.Body.String() != body[:4] {
		t.Fatalf("range body = %q", rec.Body.String())
	}
	rec = e.do("HEAD", u.RequestURI(), "", nil)
	expect(t, rec, 200)

	// Without a valid signature the route is still protected.
	bad := *u
	vals := bad.Query()
	vals.Set("s", "bogus")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 401)
	vals = u.Query()
	vals.Set("v", "0-0")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 401)
	expect(t, e.do("GET", u.Path+"?path="+q("/只读/clip.mkv"), "", nil), 401)
	// A logged-in user still gets the normal private response.
	rec = e.do("GET", bad.RequestURI(), alice, nil)
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); strings.Contains(cc, "public") {
		t.Fatalf("authenticated response is publicly cacheable: %q", cc)
	}

	// Non-video files have no CDN URL.
	writeFile(t, filepath.Join(e.ro, "note.txt"), "text")
	rec = e.do("GET", "/api/v1/fs/list?path="+q("/只读"), alice, nil)
	expect(t, rec, 200)
	for _, en := range decode[struct {
		Entries []struct {
			Name   string `json:"name"`
			CDNURL string `json:"cdn_url"`
		} `json:"entries"`
	}](t, rec).Entries {
		if en.Name == "note.txt" && en.CDNURL != "" {
			t.Fatalf("text file got a CDN URL: %q", en.CDNURL)
		}
	}

	// Admin status reports the configured domain and schedule.
	rec = e.do("GET", "/api/v1/admin/cdn", e.admin, nil)
	expect(t, rec, 200)
	if st := decode[obj](t, rec); st["enabled"] != true || st["domain"] != "https://cdn.example.test" {
		t.Fatalf("admin status = %+v", st)
	}
}

// TestSignedHLS covers the signed HLS routes: the CDN can fetch the playlist
// and already-produced segments without a session, and they carry public cache
// headers; unproduced segments and forged signatures are rejected.
func TestSignedHLS(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.CDN.Domain = "https://cdn.example.test" })
	alice := e.alice()
	if !e.a.media.HasFFmpeg() {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	clip := filepath.Join(e.rw, "clip.mp4")
	// 20 s so the ladder has several segments: segment 0 is produced up front,
	// a later one is requested through the signature only.
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=20:size=320x240:rate=25",
		"-f", "lavfi", "-i", "sine=duration=20", "-shortest", "-pix_fmt", "yuv420p", clip).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg: %v %s", err, out)
	}
	rec := e.do("POST", "/api/v1/media/transcode", alice, obj{"path": "/可写/clip.mp4", "quality": "480p", "bitrate": 2000})
	expect(t, rec, 200)
	id := decode[obj](t, rec)["id"].(string)
	// Produce segment 0 so there is something to serve.
	expect(t, e.do("GET", "/api/v1/media/hls/"+id+"/0.ts", alice, nil), 200)

	version, ok := e.a.media.HLSVersion(id)
	if !ok {
		t.Fatal("session has no version")
	}
	sig := e.a.auth.CDNSignature(media.HLSPlaylistPath(id), version)
	plURL := "/api/v1/media/hls/" + id + "/index.m3u8?v=" + q(version) + "&s=" + q(sig)
	rec = e.do("GET", plURL, "", nil) // no session: the signature is the credential
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "public") {
		t.Fatalf("playlist Cache-Control = %q", cc)
	}
	if body := rec.Body.String(); !strings.Contains(body, "0.ts?v="+version) || !strings.Contains(body, "&s="+sig) {
		t.Fatalf("signed playlist = %s", body)
	}
	segURL := "/api/v1/media/hls/" + id + "/0.ts?v=" + q(version) + "&s=" + q(sig)
	rec = e.do("GET", segURL, "", nil)
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "public, max-age") {
		t.Fatalf("segment Cache-Control = %q", cc)
	}
	if rec.Header().Get("Content-Type") != "video/mp2t" {
		t.Fatalf("segment Content-Type = %q", rec.Header().Get("Content-Type"))
	}
	// A signed request for a segment that was never produced transcodes it on
	// demand (a CDN viewer is a real viewer).
	rec = e.do("GET", "/api/v1/media/hls/"+id+"/2.ts?v="+q(version)+"&s="+q(sig), "", nil)
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "public") {
		t.Fatalf("on-demand segment Cache-Control = %q", cc)
	}
	// Out-of-range segments and forged signatures still fail.
	expect(t, e.do("GET", "/api/v1/media/hls/"+id+"/999.ts?v="+q(version)+"&s="+q(sig), "", nil), 404)
	// A forged signature falls back to credential auth, which fails.
	expect(t, e.do("GET", "/api/v1/media/hls/"+id+"/index.m3u8?v="+q(version)+"&s=bogus", "", nil), 401)
	// The normal (session) path still works and stays private.
	rec = e.do("GET", "/api/v1/media/hls/"+id+"/index.m3u8", alice, nil)
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); strings.Contains(cc, "public") {
		t.Fatalf("authenticated playlist is publicly cacheable: %q", cc)
	}
}

// TestMediaInfoCDNCache covers the cache status shown next to a video's
// details: HEAD requests report every edge's cf-cache-status/Age and must not
// warm the object themselves.
func TestMediaInfoCDNCache(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	var gets int32
	edge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			atomic.AddInt32(&gets, 1)
		}
		w.Header().Set("cf-cache-status", "MISS")
		w.Header().Set("cf-ray", "abc123-AMS")
		w.WriteHeader(http.StatusOK)
	}))
	defer edge.Close()
	doh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Status":0,"Answer":[{"name":"x","type":1,"TTL":60,"data":"127.0.0.1"}]}`)
	}))
	defer doh.Close()

	e := newEnv(t, func(c *config.Config) {
		c.CDN.Domain = edge.URL
		c.CDN.DoH = doh.URL
	})
	alice := e.alice()
	clip := filepath.Join(e.rw, "clip.mp4")
	if out, err := exec.Command("ffmpeg", "-v", "error", "-y", "-f", "lavfi", "-i", "testsrc=duration=2:size=160x120:rate=25",
		"-pix_fmt", "yuv420p", clip).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg: %v %s", err, out)
	}
	type mediaInfoResp struct {
		CDNCache struct {
			Enabled bool   `json:"enabled"`
			Domain  string `json:"domain"`
			URL     string `json:"url"`
			Cached  bool   `json:"cached"`
			Nodes   []struct {
				Address string `json:"address"`
				Colo    string `json:"colo"`
				Status  string `json:"status"`
			} `json:"nodes"`
		} `json:"cdn_cache"`
	}

	// Probing every edge is slow, so it is opt-in: the default response must not
	// carry a cache status at all.
	rec := e.do("GET", "/api/v1/media/info?path="+q("/可写/clip.mp4"), alice, nil)
	expect(t, rec, 200)
	if cc := decode[mediaInfoResp](t, rec).CDNCache; cc.Enabled || len(cc.Nodes) != 0 {
		t.Fatalf("media info probed the CDN without being asked: %+v", cc)
	}

	rec = e.do("GET", "/api/v1/media/info?path="+q("/可写/clip.mp4")+"&cdn=1", alice, nil)
	expect(t, rec, 200)
	cc := decode[mediaInfoResp](t, rec).CDNCache
	if !cc.Enabled || cc.Domain != edge.URL || cc.Cached {
		t.Fatalf("cdn_cache = %+v", cc)
	}
	// The fake DoH only knows a loopback address, which is not a usable edge
	// address, so the probe falls back to the normal resolver ("direct").
	if len(cc.Nodes) != 1 || cc.Nodes[0].Status != "MISS" || cc.Nodes[0].Colo != "AMS" {
		t.Fatalf("cdn_cache nodes = %+v", cc.Nodes)
	}
	if !strings.Contains(cc.URL, "/api/v1/fs/raw?") || !strings.Contains(cc.URL, "path=%2F%E5%8F%AF%E5%86%99%2Fclip.mp4") {
		t.Fatalf("cdn_cache url = %q", cc.URL)
	}
	// Reporting the cache state must never fetch the file: HEAD does not fill
	// an edge cache.
	if n := atomic.LoadInt32(&gets); n != 0 {
		t.Fatalf("media info warmed the object: %d GETs", n)
	}
	// A non-video file has no cache status at all.
	writeFile(t, filepath.Join(e.rw, "note.txt"), "text")
	rec = e.do("GET", "/api/v1/media/info?path="+q("/可写/note.txt"), alice, nil)
	expect(t, rec, 415)
}
