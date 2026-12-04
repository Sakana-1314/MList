package store

import (
	"time"

	"gorm.io/gorm/clause"
)

// MediaMeta caches the listing metadata (duration, resolution) of a media
// file. The primary key is the content fingerprint of the file, not its path:
// renaming or moving a file keeps its row, and new content at the same path
// simply gets a different key. Failed records a file that has been probed and
// cannot yield metadata, so it is not probed again.
type MediaMeta struct {
	Digest    string    `gorm:"primaryKey;size:64" json:"digest"`
	Duration  float64   `gorm:"not null;default:0" json:"duration"` // 时长（秒）
	Width     int       `gorm:"not null;default:0" json:"width"`
	Height    int       `gorm:"not null;default:0" json:"height"`
	Failed    bool      `gorm:"not null;default:false" json:"failed"`
	UpdatedAt time.Time `json:"updated_at"`
}

// LoadMediaMeta returns the cached metadata for the given fingerprints.
// Unknown digests are simply absent from the result.
func (s *Store) LoadMediaMeta(digests []string) (map[string]MediaMeta, error) {
	out := make(map[string]MediaMeta, len(digests))
	const chunk = 500
	for i := 0; i < len(digests); i += chunk {
		end := i + chunk
		if end > len(digests) {
			end = len(digests)
		}
		var rows []MediaMeta
		if err := s.db.Where("digest IN ?", digests[i:end]).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, r := range rows {
			out[r.Digest] = r
		}
	}
	return out, nil
}

// SaveMediaMeta upserts cached metadata rows.
func (s *Store) SaveMediaMeta(rows []MediaMeta) error {
	if len(rows) == 0 {
		return nil
	}
	now := time.Now()
	for i := range rows {
		rows[i].UpdatedAt = now
	}
	return s.db.Clauses(clause.OnConflict{UpdateAll: true}).CreateInBatches(&rows, 200).Error
}

// PruneMediaMeta deletes rows not touched since before the given time. Rows
// outlive the files they describe (they are keyed by content), so stale entries
// are cleaned up on a schedule instead of on delete.
func (s *Store) PruneMediaMeta(before time.Time) (int64, error) {
	res := s.db.Where("updated_at < ?", before).Delete(&MediaMeta{})
	return res.RowsAffected, res.Error
}
