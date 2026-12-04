package vfs

import (
	"os"
	"path/filepath"
	"testing"
)

// TestListMediaMeta checks that the media hook receives one real path per
// entry, that its values land on the right entries, and that it can mark an
// entry pending.
func TestListMediaMeta(t *testing.T) {
	e := newEnv(t)
	e.write(filepath.Join(e.rw, "a.mp4"), "1234")
	e.write(filepath.Join(e.rw, "b.jpg"), "12")
	e.write(filepath.Join(e.rw, "c.txt"), "x")
	os.MkdirAll(filepath.Join(e.rw, "adir"), 0o755)

	var gotReals []string
	var gotProbe []bool
	old := mediaMetaFill
	mediaMetaFill = func(entries []Entry, reals []string, probe bool) {
		if len(entries) != len(reals) {
			t.Fatalf("entries %d != reals %d", len(entries), len(reals))
		}
		gotReals = append([]string{}, reals...)
		gotProbe = append(gotProbe, probe)
		for i := range entries {
			switch entries[i].Name {
			case "a.mp4":
				entries[i].Duration = 42.5
				entries[i].Width, entries[i].Height = 1920, 1080
			case "b.jpg":
				entries[i].Width, entries[i].Height = 800, 600
				entries[i].MetaPending = true
			}
		}
	}
	t.Cleanup(func() { mediaMetaFill = old })

	es, _, err := e.fs.WithMediaMeta().List("/rw")
	if err != nil {
		t.Fatal(err)
	}
	if len(gotProbe) != 1 || !gotProbe[0] {
		t.Fatalf("hook not called with probe=true: %v", gotProbe)
	}
	if len(gotReals) != len(es) {
		t.Fatalf("hook got %d reals for %d entries", len(gotReals), len(es))
	}
	byName := map[string]Entry{}
	for _, en := range es {
		byName[en.Name] = en
	}
	if a := byName["a.mp4"]; a.Duration != 42.5 || a.Width != 1920 || a.Height != 1080 || a.MetaPending {
		t.Fatalf("a.mp4: %+v", a)
	}
	if b := byName["b.jpg"]; b.Width != 800 || b.Height != 600 || !b.MetaPending {
		t.Fatalf("b.jpg: %+v", b)
	}
	if c := byName["c.txt"]; c.Duration != 0 || c.Width != 0 {
		t.Fatalf("c.txt got media meta: %+v", c)
	}
	// The hook sees real (local) paths, never virtual ones.
	for _, r := range gotReals {
		if _, err := os.Stat(r); err != nil {
			t.Fatalf("reals must be local paths: %q", r)
		}
	}
}

// TestStatMediaMeta: Stat asks for metadata with probe=true on a single entry.
func TestStatMediaMeta(t *testing.T) {
	e := newEnv(t)
	e.write(filepath.Join(e.rw, "v.mkv"), "1234")
	old := mediaMetaFill
	var calls int
	mediaMetaFill = func(entries []Entry, reals []string, probe bool) {
		calls++
		if len(entries) != 1 || !probe {
			t.Fatalf("unexpected call: %d entries probe=%v", len(entries), probe)
		}
		entries[0].Duration = 7
	}
	t.Cleanup(func() { mediaMetaFill = old })
	st, err := e.fs.WithMediaMeta().Stat("/rw/v.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || st.Duration != 7 {
		t.Fatalf("calls=%d entry=%+v", calls, st)
	}
}

// TestMetaRelevant covers the kinds the media service is asked about.
func TestMetaRelevant(t *testing.T) {
	for _, k := range []string{KindVideo, KindImage} {
		if !MetaRelevant(k) {
			t.Errorf("%s should be relevant", k)
		}
	}
	// Audio is deliberately irrelevant: nothing shows its duration, and probing
	// a music folder would cost one ffprobe per track.
	for _, k := range []string{KindDir, KindText, KindPDF, KindArchive, KindOther, KindAudio} {
		if MetaRelevant(k) {
			t.Errorf("%s should not be relevant", k)
		}
	}
}

// TestListSkipsMediaMetaByDefault: WebDAV/S3 listings must not pay for header
// reads, so the hook is opt-in.
func TestListSkipsMediaMetaByDefault(t *testing.T) {
	e := newEnv(t)
	e.write(filepath.Join(e.rw, "a.mp4"), "1234")
	old := mediaMetaFill
	calls := 0
	mediaMetaFill = func([]Entry, []string, bool) { calls++ }
	t.Cleanup(func() { mediaMetaFill = old })
	if _, _, err := e.fs.List("/rw"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("default listing invoked the media hook %d times", calls)
	}
	if _, err := e.fs.Stat("/rw/a.mp4"); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("default stat invoked the media hook %d times", calls)
	}
}
