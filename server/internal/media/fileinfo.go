package media

import (
	"io/fs"
	"time"
)

// staticFileInfo is the minimal fs.FileInfo the transcode pipeline needs when
// a session is rebuilt from persisted metadata instead of a local stat.
type staticFileInfo struct {
	name    string
	size    int64
	modTime time.Time
}

func (f *staticFileInfo) Name() string       { return f.name }
func (f *staticFileInfo) Size() int64        { return f.size }
func (f *staticFileInfo) Mode() fs.FileMode  { return 0o644 }
func (f *staticFileInfo) ModTime() time.Time { return f.modTime }
func (f *staticFileInfo) IsDir() bool        { return false }
func (f *staticFileInfo) Sys() any           { return nil }
