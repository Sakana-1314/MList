package media

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Media caches (thumbnails, converted subtitles, HLS segments, ffprobe
// results) are keyed by the *content* of the source file, never by its path.
// Moving, renaming or re-mounting a file therefore keeps its cache, and two
// identical files share one entry.
//
// Hashing a large video in full would cost as much as transcoding it, so the
// fingerprint only reads the head and the tail of the file (plus its size).
// Collisions require two files of exactly the same size whose first and last
// 64 KiB are identical: negligible for a personal library.
const (
	// fingerprintSmall reads the whole file up to this size.
	fingerprintSmall = 1 << 20 // 1 MiB
	// fingerprintChunk is how much of the head and tail a large file contributes.
	fingerprintChunk = 64 << 10 // 64 KiB
	// fingerprintMemoMax bounds the memo. Directory listings fingerprint every
	// previewable file, so a large library fills this quickly; entries beyond the
	// bound are evicted oldest-first. On disk that is roughly 30 MB of JSON.
	fingerprintMemoMax = 200000
	// fingerprintSaveInterval is how often the memo is flushed to disk.
	fingerprintSaveInterval = 5 * time.Minute
)

func hashChunks(h io.Writer, f *os.File, size int64) error {
	buf := make([]byte, fingerprintChunk)
	// Head.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if _, err := io.CopyBuffer(h, io.LimitReader(f, fingerprintChunk), buf); err != nil {
		return err
	}
	if size > fingerprintChunk {
		// Tail (may overlap the head for files just above the chunk size).
		start := size - fingerprintChunk
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return err
		}
		if _, err := io.CopyBuffer(h, io.LimitReader(f, fingerprintChunk), buf); err != nil {
			return err
		}
	}
	return nil
}

// fileFingerprint returns a stable content hash of the file at real.
func fileFingerprint(real string, size int64) (string, error) {
	f, err := os.Open(real)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00", size)
	if size <= fingerprintSmall {
		if _, err := io.Copy(h, f); err != nil {
			return "", err
		}
	} else if err := hashChunks(h, f, size); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// fingerprintMemo records the fingerprint of a file so the same head/tail is
// not read again on the next listing.
//
// It is also persisted to disk: keeping it only in memory meant that every
// restart (and every eviction beyond the previous 4096-entry cap) made the
// first visit to a large media folder read every file again — about 4 seconds
// for a 533-image folder on a spinning disk. Loading it back at startup is a
// few hundred milliseconds.
type fingerprintMemo struct {
	mu    sync.Mutex
	items map[string]string
	order []string
	// path is the JSON file holding the memo across restarts ("" = memory only).
	path  string
	dirty bool
}

func newFingerprintMemo() *fingerprintMemo {
	return &fingerprintMemo{items: map[string]string{}}
}

// setPath points the memo at a persisted file and loads what is already there.
func (m *fingerprintMemo) setPath(path string) {
	if path == "" {
		return
	}
	m.mu.Lock()
	m.path = path
	m.mu.Unlock()
	m.load(path)
}

func (m *fingerprintMemo) get(key string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.items[key]
	return v, ok
}

func (m *fingerprintMemo) put(key, value string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[key]; ok {
		return
	}
	m.items[key] = value
	m.order = append(m.order, key)
	m.dirty = true
	if len(m.order) > fingerprintMemoMax {
		evict := len(m.order) - fingerprintMemoMax
		for _, k := range m.order[:evict] {
			delete(m.items, k)
		}
		m.order = append([]string(nil), m.order[evict:]...)
	}
}

// save writes the memo to its file. It is a no-op when nothing changed (or when
// no path is configured), so the periodic flush is cheap.
func (m *fingerprintMemo) save() error {
	m.mu.Lock()
	if m.path == "" || !m.dirty {
		m.mu.Unlock()
		return nil
	}
	items := make(map[string]string, len(m.items))
	for k, v := range m.items {
		items[k] = v
	}
	path := m.path
	m.dirty = false
	m.mu.Unlock()

	b, err := json.Marshal(struct {
		Version int               `json:"version"`
		Items   map[string]string `json:"items"`
	}{Version: 1, Items: items})
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// load reads the persisted memo. A missing or corrupt file just means starting
// empty: the digests are always recomputable from the files themselves.
func (m *fingerprintMemo) load(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var f struct {
		Items map[string]string `json:"items"`
	}
	if json.Unmarshal(b, &f) != nil || len(f.Items) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.path != path {
		return
	}
	m.items = f.Items
	m.order = make([]string, 0, len(f.Items))
	for k := range f.Items {
		m.order = append(m.order, k)
	}
	if len(m.order) > fingerprintMemoMax {
		evict := len(m.order) - fingerprintMemoMax
		for _, k := range m.order[:evict] {
			delete(m.items, k)
		}
		m.order = append([]string(nil), m.order[evict:]...)
	}
}

// Fingerprint returns the content fingerprint of a source file. size and
// mtime come from the caller's stat call; mtime only keys the in-memory memo,
// never the cache key itself.
func (s *Service) Fingerprint(real string, size int64, mtime time.Time) (string, error) {
	memoKey := fmt.Sprintf("%s|%d|%d", real, size, mtime.UnixNano())
	if v, ok := s.fpMemo.get(memoKey); ok {
		return v, nil
	}
	v, err := fileFingerprint(real, size)
	if err != nil {
		return "", err
	}
	s.fpMemo.put(memoKey, v)
	return v, nil
}

// SetFingerprintState persists the fingerprint memo in path. Call before
// serving; an empty path keeps the memo in memory only.
func (s *Service) SetFingerprintState(path string) { s.fpMemo.setPath(path) }

// startFingerprintSaver flushes the memo periodically and once more on Close.
func (s *Service) startFingerprintSaver() {
	s.fpWg.Add(1)
	go func() {
		defer s.fpWg.Done()
		t := time.NewTicker(fingerprintSaveInterval)
		defer t.Stop()
		for {
			select {
			case <-s.fpStop:
				return
			case <-t.C:
				if err := s.fpMemo.save(); err != nil {
					slog.Warn("media: 保存指纹缓存失败", "err", err)
				}
			}
		}
	}()
}
