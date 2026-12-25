package media

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"log/slog"

	"github.com/Sakana-1314/MList/server/internal/cache"
)

// Persisted index of transcode sessions.
//
// Segments live in cache/transcode/<session id> and survive a restart, but the
// session metadata (source path, duration, bitrate) only lived in memory. The
// index keeps enough of it to render a playlist and to tell the CDN warmer
// which segments already exist, so transcoded output can be cached even when
// nobody is watching.

// HLSSegment is one produced HLS segment.
type HLSSegment struct {
	Index int
	Size  int64
}

// HLSWarmTarget is a transcoded session's cacheable output.
type HLSWarmTarget struct {
	ID       string // session id (also the cache directory name)
	VPath    string // source video's virtual path
	Quality  string
	Bitrate  int // kbit/s
	Codec    string
	Segments []HLSSegment // segments already produced on disk
}

type hlsRecord struct {
	VPath    string  `json:"path"`
	Quality  string  `json:"quality"`
	Bitrate  int     `json:"bitrate"`
	Codec    string  `json:"codec"`
	Audio    int     `json:"audio"`
	Duration float64 `json:"duration"`
	SegDur   int     `json:"seg_dur"`
	// FirstSeg is the fast-start length of segment 0 (0 = uniform segments).
	FirstSeg float64   `json:"first_seg,omitempty"`
	NSeg     int       `json:"nseg"`
	Updated  time.Time `json:"updated"`
}

type hlsIndex struct {
	mu    sync.Mutex
	path  string
	recs  map[string]hlsRecord
	dirty bool
}

func newHLSIndex(path string) *hlsIndex {
	idx := &hlsIndex{path: path, recs: map[string]hlsRecord{}}
	if b, err := os.ReadFile(path); err == nil {
		var f struct {
			Sessions map[string]hlsRecord `json:"sessions"`
		}
		if json.Unmarshal(b, &f) == nil && f.Sessions != nil {
			idx.recs = f.Sessions
		}
	}
	return idx
}

func (x *hlsIndex) put(id string, r hlsRecord) {
	x.mu.Lock()
	defer x.mu.Unlock()
	r.Updated = time.Now()
	x.recs[id] = r
	x.dirty = true
}

func (x *hlsIndex) get(id string) (hlsRecord, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	r, ok := x.recs[id]
	return r, ok
}

func (x *hlsIndex) drop(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if _, ok := x.recs[id]; ok {
		delete(x.recs, id)
		x.dirty = true
	}
}

func (x *hlsIndex) all() map[string]hlsRecord {
	x.mu.Lock()
	defer x.mu.Unlock()
	out := make(map[string]hlsRecord, len(x.recs))
	for k, v := range x.recs {
		out[k] = v
	}
	return out
}

// save writes the index atomically when it changed.
func (x *hlsIndex) save() error {
	x.mu.Lock()
	if !x.dirty {
		x.mu.Unlock()
		return nil
	}
	b, err := json.Marshal(struct {
		Sessions map[string]hlsRecord `json:"sessions"`
	}{Sessions: x.recs})
	x.dirty = false
	x.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(x.path), 0o755); err != nil {
		return err
	}
	tmp := x.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, x.path)
}

// hlsWarmIndexPath is the index location inside the transcode cache bucket.
func (s *Service) hlsWarmIndexPath() string {
	return filepath.Join(s.cache.BucketDir(cache.Transcode), "sessions.json")
}

// recordHLS persists the metadata of a session so its output stays reachable
// (and warmable) across restarts and cache evictions of the in-memory state.
func (s *Service) recordHLS(se *hlsSession) {
	if s.hlsIdx == nil {
		return
	}
	s.hlsIdx.put(se.ID, hlsRecord{
		VPath: se.VPath, Quality: se.Quality, Bitrate: se.Bitrate, Codec: se.Codec,
		Audio: se.Audio, Duration: se.Duration, SegDur: se.SegDur, FirstSeg: se.FirstSeg, NSeg: se.NSeg,
	})
	if err := s.hlsIdx.save(); err != nil {
		slog.Warn("hls: 保存会话索引失败", "err", err)
	}
}

// forgetHLS drops a session's metadata once its cache directory is gone.
func (s *Service) forgetHLS(id string) {
	if s.hlsIdx == nil {
		return
	}
	s.hlsIdx.drop(id)
	if err := s.hlsIdx.save(); err != nil {
		slog.Warn("hls: 保存会话索引失败", "err", err)
	}
}

// HLSWarmTargets lists transcoded sessions that still have segments on disk.
// Transcoded segments are small compared to their sources, so the CDN warmer
// can push all of them.
// The CDN warmer uses it to push already-produced output to the edge.
func (s *Service) HLSWarmTargets() []HLSWarmTarget {
	if s.hlsIdx == nil || s.cache == nil {
		return nil
	}
	var out []HLSWarmTarget
	for id, rec := range s.hlsIdx.all() {
		dir := filepath.Join(s.cache.BucketDir(cache.Transcode), id)
		des, err := os.ReadDir(dir)
		if err != nil {
			s.forgetHLS(id)
			continue
		}
		var segs []HLSSegment
		for _, de := range des {
			if de.IsDir() || !strings.HasSuffix(de.Name(), ".ts") {
				continue
			}
			n, err := strconv.Atoi(strings.TrimSuffix(de.Name(), ".ts"))
			if err != nil || n < 0 || n >= rec.NSeg {
				continue
			}
			info, err := de.Info()
			if err != nil {
				continue
			}
			segs = append(segs, HLSSegment{Index: n, Size: info.Size()})
		}
		if len(segs) == 0 {
			continue
		}
		sort.Slice(segs, func(i, j int) bool { return segs[i].Index < segs[j].Index })
		out = append(out, HLSWarmTarget{
			ID: id, VPath: rec.VPath, Quality: rec.Quality, Bitrate: rec.Bitrate, Codec: rec.Codec, Segments: segs,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].VPath < out[j].VPath })
	return out
}

// playlistText renders the VOD playlist for a known session shape.
func playlistText(duration float64, segDur int, firstSeg float64, query string) string {
	lay := newSegLayout(duration, segDur, firstSeg)
	var b strings.Builder
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-PLAYLIST-TYPE:VOD\n", lay.target())
	if query != "" {
		query = "?" + query
	}
	for i := 0; i < lay.n; i++ {
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n%d.ts%s\n", lay.durOf(i), i, query)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

func ceil(f float64) float64 {
	n := float64(int64(f))
	if f > n {
		return n + 1
	}
	return n
}

// SignedPlaylist renders a playlist for a session identified only by its id,
// which is what a CDN-cached (signed) URL needs: it must not depend on the
// viewer having a session in this process.
func (s *Service) SignedPlaylist(id, query string) (string, error) {
	if s.hlsIdx == nil {
		return "", ErrSessionNotFound
	}
	if rec, ok := s.hlsIdx.get(id); ok {
		return playlistText(rec.Duration, rec.SegDur, rec.FirstSeg, query), nil
	}
	return "", ErrSessionNotFound
}

// HLSPlaylistPath is the signature payload of a session's signed HLS URLs
// (the playlist and every segment). It is stable for a session: the id already
// contains the source fingerprint, quality, bitrate, codec and segment length.
func HLSPlaylistPath(id string) string { return "/media/hls/" + id + "/index.m3u8" }

// HLSVersion is the version signed into HLS URLs. It changes only when the
// session's shape changes (segment count or length), never on every view, so
// the edge cache survives restarts and repeated playback.
func (s *Service) HLSVersion(id string) (string, bool) {
	if s.hlsIdx == nil {
		return "", false
	}
	rec, ok := s.hlsIdx.get(id)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("h%d-%d-%g", rec.NSeg, rec.SegDur, rec.FirstSeg), true
}

// SessionExists reports whether id is a known transcode session (live or cached).
func (s *Service) SessionExists(id string) bool {
	if s.hlsIdx == nil {
		return false
	}
	_, ok := s.hlsIdx.get(id)
	return ok
}

// SignedSession returns the persisted shape of a session, so the API layer can
// rebuild a live session from a VPath when a signed (CDN) request needs a
// segment that has not been produced yet.
func (s *Service) SignedSession(id string) (vpath, quality, codec string, bitrate, audio int, ok bool) {
	if s.hlsIdx == nil {
		return "", "", "", 0, 0, false
	}
	rec, found := s.hlsIdx.get(id)
	if !found {
		return "", "", "", 0, 0, false
	}
	return rec.VPath, rec.Quality, rec.Codec, rec.Bitrate, rec.Audio, true
}

// EnsureSegment produces segment n on behalf of an anonymous CDN viewer. The
// session is rebuilt from the persisted record (the id is derived from the
// source fingerprint and the record's options, so it matches), which is what
// lets a signed URL transcode on demand instead of only serving warm output.
func (s *Service) EnsureSegment(ctx context.Context, id, real, vpath string, size int64, modTime time.Time, n int) (string, error) {
	if p, ok := s.SegmentFile(id, n); ok {
		return p, nil
	}
	_, quality, codec, bitrate, audio, ok := s.SignedSession(id)
	if !ok {
		return "", ErrSessionNotFound
	}
	fi := &staticFileInfo{name: filepath.Base(vpath), size: size, modTime: modTime}
	se, err := s.CreateSession(ctx, cdnUserID, "cdn", real, vpath, fi, TranscodeOptions{
		Quality: quality, Bitrate: bitrate, Codec: codec, Audio: audio,
	})
	if err != nil {
		return "", err
	}
	if se.ID != id {
		return "", ErrSessionNotFound
	}
	return s.Segment(ctx, id, cdnUserID, n)
}

// cdnUserID owns sessions started by signed (CDN) requests.
const cdnUserID uint = 0

// SegmentFile returns the cached segment file of id without any user binding,
// which is what a signed (CDN) segment request serves. ok is false when the
// segment has not been produced yet.
func (s *Service) SegmentFile(id string, n int) (string, bool) {
	if s.hlsIdx == nil || s.cache == nil {
		return "", false
	}
	rec, ok := s.hlsIdx.get(id)
	if !ok || n < 0 || n >= rec.NSeg {
		return "", false
	}
	p := filepath.Join(s.cache.BucketDir(cache.Transcode), id, strconv.Itoa(n)+".ts")
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return "", false
	}
	cache.Touch(p)
	return p, true
}
