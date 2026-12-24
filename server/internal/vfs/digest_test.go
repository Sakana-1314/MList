package vfs

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A listing fingerprints every previewable file exactly once (in parallel) and
// leaves the rest alone. Fingerprinting is the expensive part of listing a
// large media folder, so this also guards the "one read per file" property.
func TestListFillsDigests(t *testing.T) {
	e := newEnv(t)
	const files = 12
	for i := 0; i < files; i++ {
		e.write(filepath.Join(e.rw, fmt.Sprintf("clip%02d.mp4", i)), "content")
	}
	e.write(filepath.Join(e.rw, "note.txt"), "x")

	oldFP, oldAvail, oldDigest := Fingerprint, FFmpegAvailable, OnDigest
	FFmpegAvailable = true
	var mu sync.Mutex
	seen := map[string]int{}
	registered := map[string]string{}
	Fingerprint = func(real string, size int64, mtime time.Time) (string, error) {
		mu.Lock()
		seen[filepath.Base(real)]++
		mu.Unlock()
		return "d-" + filepath.Base(real), nil
	}
	OnDigest = func(digest, real string, size int64, mtime time.Time) {
		mu.Lock()
		registered[digest] = filepath.Base(real)
		mu.Unlock()
	}
	t.Cleanup(func() { Fingerprint, FFmpegAvailable, OnDigest = oldFP, oldAvail, oldDigest })

	entries, _, err := e.fs.List("/rw")
	if err != nil {
		t.Fatal(err)
	}
	videos := 0
	for _, en := range entries {
		if en.IsDir {
			continue
		}
		if en.Kind != KindVideo {
			if en.Thumb != "" {
				t.Fatalf("%s must not be fingerprinted: %q", en.Name, en.Thumb)
			}
			continue
		}
		if want := "d-" + en.Name; en.Thumb != want {
			t.Fatalf("%s thumb = %q, want %q", en.Name, en.Thumb, want)
		}
		videos++
	}
	if videos != files {
		t.Fatalf("listed %d videos, want %d", videos, files)
	}
	if len(seen) != files {
		t.Fatalf("fingerprinted %d files, want %d", len(seen), files)
	}
	for name, n := range seen {
		if n != 1 {
			t.Fatalf("%s fingerprinted %d times, want 1", name, n)
		}
	}
	if len(registered) != files {
		t.Fatalf("OnDigest saw %d digests, want %d", len(registered), files)
	}
	for digest, name := range registered {
		if digest != "d-"+name {
			t.Fatalf("OnDigest(%q) registered as %s", digest, name)
		}
	}
}

// Protocol servers (WebDAV/S3) and pickers never render previews, so a listing
// built for them must not read any file for a fingerprint.
func TestListWithoutDigests(t *testing.T) {
	e := newEnv(t)
	e.write(filepath.Join(e.rw, "a.mp4"), "content")

	oldFP, oldAvail, oldDigest := Fingerprint, FFmpegAvailable, OnDigest
	FFmpegAvailable = true
	calls := 0
	Fingerprint = func(real string, size int64, mtime time.Time) (string, error) {
		calls++
		return "d", nil
	}
	OnDigest = func(digest, real string, size int64, mtime time.Time) { calls++ }
	t.Cleanup(func() { Fingerprint, FFmpegAvailable, OnDigest = oldFP, oldAvail, oldDigest })

	entries, _, err := e.fs.WithoutDigests().List("/rw")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("fingerprinted %d times, want 0", calls)
	}
	for _, en := range entries {
		if en.Thumb != "" {
			t.Fatalf("%s got a thumb without digests: %q", en.Name, en.Thumb)
		}
	}

	// Stat must skip it as well.
	if _, err := e.fs.Stat("/rw/a.mp4"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("Stat fingerprinted %d times, want 0", calls)
	}

	// The UI filesystem still fingerprints (WithDigests restores the default).
	if _, _, err := e.fs.WithDigests().List("/rw"); err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("WithDigests did not fingerprint")
	}
}

// A lightweight listing (directory pickers) must not read media headers either:
// opening a file for its duration costs about as much as the fingerprint.
func TestListWithoutMediaMeta(t *testing.T) {
	e := newEnv(t)
	e.write(filepath.Join(e.rw, "a.mp4"), "1234")

	calls := 0
	old := mediaMetaFill
	mediaMetaFill = func(entries []Entry, reals []string, probe bool) { calls++ }
	t.Cleanup(func() { mediaMetaFill = old })

	// The protocol filesystem has media metadata off by default.
	if _, _, err := e.fs.List("/rw"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("media meta filled %d times without WithMediaMeta", calls)
	}
	if _, _, err := e.fs.WithMediaMeta().List("/rw"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("media meta calls = %d, want 1", calls)
	}
	// WithoutMediaMeta overrides a previous WithMediaMeta on the same filesystem.
	if _, _, err := e.fs.WithoutMediaMeta().List("/rw"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("WithoutMediaMeta still filled meta: calls = %d", calls)
	}
}
