package media

import (
	"context"
	"log/slog"
	"runtime"
	"strconv"
	"time"

	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// Listing metadata (duration, resolution).
//
// Computing it must not cost a process per file: ffprobe takes ~30 ms just to
// start, so probing a folder of videos synchronously would stall the listing.
// The pipeline is therefore:
//
//  1. an in-memory memo (per digest),
//  2. a SQLite row per content digest (survives restarts),
//  3. a pure Go header read (moov/mvhd for MP4/MOV, Info/Tracks for MKV, image
//     headers) — tens of microseconds per file,
//  4. only what is left goes to a bounded background ffprobe queue, and the
//     entry reports MetaPending so the client can refresh later.
const (
	metaMemoMax = 8192
	// metaProbeQueue bounds the pending-work queue; overflowing files are left
	// pending and retried on the next listing.
	metaProbeQueue = 4096
	metaSaveBatch  = 200
)

// MetaRecord is one cached metadata row, keyed by content digest.
type MetaRecord struct {
	Digest   string  // 内容摘要（Entry.Thumb）
	Duration float64 // 时长（秒）；图片为 0
	Width    int     // 宽度（像素）
	Height   int     // 高度（像素）
	// Failed marks a file that has been probed and cannot yield metadata, so it
	// is not probed again on every listing.
	Failed bool
}

// MetaPersistence stores metadata rows across restarts. The app wires it to the
// SQLite store; leaving it nil only loses the persistence layer.
type MetaPersistence interface {
	LoadMediaMeta(digests []string) (map[string]MetaRecord, error)
	SaveMediaMeta(rows []MetaRecord) error
	PruneMediaMeta(before time.Time) (int64, error)
}

type metaJob struct {
	key    string // memo/queue key
	digest string // content digest ("" when unavailable)
	real   string
	name   string
	size   int64
	mtime  time.Time
	kind   string
}

// SetMetaPersistence wires the durable cache. Call before serving; workers
// started in New read it through the mutex so this can also be set later.
func (s *Service) SetMetaPersistence(p MetaPersistence) {
	s.metaMu.Lock()
	s.metaPersistence = p
	s.metaMu.Unlock()
}

func (s *Service) metaStore() MetaPersistence {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	return s.metaPersistence
}

// FillListingMeta implements vfs.MediaMetaFill: it fills Duration/Width/Height
// on entries of one directory, doing at most a cache lookup and a header read
// per file.
func (s *Service) FillListingMeta(entries []vfs.Entry, reals []string, probe bool) {
	if len(reals) < len(entries) {
		return
	}
	idx := make([]int, 0, len(entries))
	for i := range entries {
		if entries[i].IsDir || !vfs.MetaRelevant(entries[i].Kind) {
			continue
		}
		idx = append(idx, i)
	}
	if len(idx) == 0 {
		return
	}

	// One store query for every digest that the memory memo does not know.
	var needDB []string
	seen := map[string]bool{}
	for _, i := range idx {
		d := entries[i].Thumb
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		if _, ok := s.metaMemoGet(d); !ok {
			needDB = append(needDB, d)
		}
	}
	if store := s.metaStore(); store != nil && len(needDB) > 0 {
		if rows, err := store.LoadMediaMeta(needDB); err == nil {
			for k, r := range rows {
				s.metaMemoPut(k, r)
			}
		} else {
			slog.Warn("media meta: load from store failed", "err", err)
		}
	}

	var toSave []MetaRecord
	for _, i := range idx {
		e := &entries[i]
		key := e.Thumb
		if key == "" {
			key = metaPathKey(reals[i], e.Size, e.ModTime)
		}
		if r, ok := s.metaMemoGet(key); ok {
			applyMeta(e, r)
			continue
		}
		// Cheap path: read the container/image header in-process.
		if r, ok := headerMeta(reals[i], e.Name, e.Kind); ok {
			applyMeta(e, r)
			s.metaMemoPut(key, r)
			if e.Thumb != "" {
				toSave = append(toSave, MetaRecord{Digest: e.Thumb, Duration: r.Duration, Width: r.Width, Height: r.Height})
			}
			continue
		}
		// Expensive path: hand it to the background prober. Only when the
		// client can refresh (probe) and the file has a digest to cache under.
		if probe && e.Thumb != "" && s.hasFFmpeg {
			s.enqueueMeta(metaJob{key: e.Thumb, digest: e.Thumb, real: reals[i], name: e.Name,
				size: e.Size, mtime: e.ModTime, kind: e.Kind})
			e.MetaPending = true
		}
	}
	if len(toSave) > 0 {
		s.saveMeta(toSave)
	}
}

// applyMeta copies a cached record onto an entry. Failed records carry no data.
func applyMeta(e *vfs.Entry, r MetaRecord) {
	if r.Failed {
		return
	}
	e.Duration, e.Width, e.Height = r.Duration, r.Width, r.Height
}

// metaPathKey identifies a file whose content digest is unavailable (no
// ffmpeg), so its header result can still be memoized for this process.
func metaPathKey(real string, size int64, mtime time.Time) string {
	return "p\x00" + real + "\x00" + strconv.FormatInt(size, 10) + "\x00" + mtime.UTC().Format(time.RFC3339Nano)
}

// ---------- memory memo ----------

func (s *Service) metaMemoGet(key string) (MetaRecord, bool) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	r, ok := s.metaMemo[key]
	return r, ok
}

func (s *Service) metaMemoPut(key string, r MetaRecord) {
	s.metaMu.Lock()
	defer s.metaMu.Unlock()
	if _, ok := s.metaMemo[key]; !ok {
		s.metaMemoOrder = append(s.metaMemoOrder, key)
	}
	s.metaMemo[key] = r
	for len(s.metaMemoOrder) > metaMemoMax {
		delete(s.metaMemo, s.metaMemoOrder[0])
		s.metaMemoOrder = s.metaMemoOrder[1:]
	}
}

// ---------- background probing ----------

func (s *Service) enqueueMeta(j metaJob) {
	s.metaMu.Lock()
	if s.metaQueued[j.key] {
		s.metaMu.Unlock()
		return
	}
	if _, ok := s.metaMemo[j.key]; ok {
		s.metaMu.Unlock()
		return
	}
	s.metaQueued[j.key] = true
	s.metaMu.Unlock()

	select {
	case s.metaQueue <- j:
	default:
		// Queue full: forget the claim so the next listing retries.
		s.metaMu.Lock()
		delete(s.metaQueued, j.key)
		s.metaMu.Unlock()
	}
}

func (s *Service) metaWorker() {
	defer s.metaWg.Done()
	for {
		select {
		case <-s.metaStop:
			return
		case j := <-s.metaQueue:
			s.probeMetaJob(j)
		}
	}
}

// probeMetaJob runs one ffprobe (detached from the request that queued it).
func (s *Service) probeMetaJob(j metaJob) {
	rec := MetaRecord{Digest: j.digest, Failed: true}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	mi, err := s.Probe(ctx, j.real, j.mtime, j.size)
	cancel()
	if err == nil {
		rec.Failed = false
		if j.kind == vfs.KindVideo {
			rec.Duration = mi.Duration
		}
		if mi.Video != nil {
			rec.Width, rec.Height = mi.Video.Width, mi.Video.Height
		}
	}
	s.metaMemoPut(j.key, rec)
	if rec.Digest != "" {
		s.saveMeta([]MetaRecord{rec})
	}
	s.metaMu.Lock()
	delete(s.metaQueued, j.key)
	s.metaMu.Unlock()
}

// saveMeta queues rows for the writer; a full queue drops them (the next
// listing recomputes and queues them again).
func (s *Service) saveMeta(rows []MetaRecord) {
	if s.metaStore() == nil {
		return
	}
	select {
	case s.metaSaveCh <- rows:
	default:
	}
}

func (s *Service) metaSaver() {
	defer s.metaWg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var buf []MetaRecord
	flush := func() {
		if len(buf) == 0 {
			return
		}
		if store := s.metaStore(); store != nil {
			if err := store.SaveMediaMeta(buf); err != nil {
				slog.Warn("media meta: save failed", "rows", len(buf), "err", err)
			}
		}
		buf = nil
	}
	for {
		select {
		case <-s.metaStop:
			// Drain whatever is still queued, then flush.
			for {
				select {
				case rows := <-s.metaSaveCh:
					buf = append(buf, rows...)
				default:
					flush()
					return
				}
			}
		case rows := <-s.metaSaveCh:
			buf = append(buf, rows...)
			if len(buf) >= metaSaveBatch {
				flush()
			}
		case <-ticker.C:
			flush()
		}
	}
}

// metaPruner drops rows for files that have not been listed for a long time.
// Rows are keyed by content, so a pruned file is simply re-read (in-process) the
// next time it is listed.
func (s *Service) metaPruner() {
	defer s.metaWg.Done()
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-s.metaStop:
			return
		case <-ticker.C:
			store := s.metaStore()
			if store == nil {
				continue
			}
			n, err := store.PruneMediaMeta(time.Now().AddDate(0, 0, -180))
			if err != nil {
				slog.Warn("media meta: prune failed", "err", err)
			} else if n > 0 {
				slog.Info("media meta: pruned stale rows", "rows", n)
			}
		}
	}
}

func (s *Service) startMetaWorkers() {
	workers := runtime.NumCPU()
	if workers > 4 {
		workers = 4
	}
	if workers < 2 {
		workers = 2
	}
	s.metaWg.Add(workers)
	for i := 0; i < workers; i++ {
		go s.metaWorker()
	}
	s.metaWg.Add(1)
	go s.metaSaver()
	// The pruner runs even without a store: it simply skips ticks until one is
	// wired, which happens after New so the store cannot gate the start.
	s.metaWg.Add(1)
	go s.metaPruner()
}

func (s *Service) stopMeta() {
	if s.metaStop == nil {
		return
	}
	close(s.metaStop)
	s.metaWg.Wait()
	s.metaStop = nil
}
