package cdn

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// fileRecord is the persisted warm result of one video.
type fileRecord struct {
	Version   string            `json:"v"`
	Size      int64             `json:"size"`
	Status    string            `json:"status"`
	Nodes     map[string]string `json:"nodes,omitempty"`
	CheckedAt time.Time         `json:"checked_at"`
	Error     string            `json:"error,omitempty"`
}

// maxStateFiles bounds the persisted map so a pathological library cannot grow
// the state file without limit.
const maxStateFiles = 200000

// state keeps the per-file warm results across restarts, so a server restart
// does not re-download gigabytes that the edge already holds.
type state struct {
	mu    sync.Mutex
	path  string
	files map[string]fileRecord
}

func loadState(path string) *state {
	s := &state{path: path, files: map[string]fileRecord{}}
	b, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	var f struct {
		Files map[string]fileRecord `json:"files"`
	}
	if err := json.Unmarshal(b, &f); err == nil && f.Files != nil {
		s.files = f.Files
	}
	return s
}

func (s *state) get(path string) fileRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[path]
}

func (s *state) put(path string, r fileRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[path]; !ok && len(s.files) >= maxStateFiles {
		return
	}
	s.files[path] = r
}

func (s *state) totals(bytesWarmed int64) Totals {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := Totals{Files: len(s.files), BytesWarmed: bytesWarmed}
	for _, r := range s.files {
		switch r.Status {
		case StatusCached:
			t.Cached++
		case StatusUncacheable:
			t.Uncacheable++
		case StatusFailed:
			t.Failed++
		default:
			t.Pending++
		}
	}
	return t
}

// save writes the state atomically (temp file + rename).
func (s *state) save() error {
	s.mu.Lock()
	data, err := json.Marshal(struct {
		Saved time.Time             `json:"saved_at"`
		Files map[string]fileRecord `json:"files"`
	}{Saved: time.Now(), Files: s.files})
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
