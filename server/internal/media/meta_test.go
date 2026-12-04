package media

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Sakana-1314/MList/server/internal/vfs"
)

func nearVal(a, b, tol float64) bool { return a > b-tol && a < b+tol }

// TestHeaderMetaMP4 checks the in-process moov/mvhd path against ffprobe on
// faststart and non-faststart files.
func TestHeaderMetaMP4(t *testing.T) {
	env := newEnv(t, nil)
	args := []string{"-f", "lavfi", "-i", "testsrc2=size=640x360:duration=6:rate=25",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p"}
	fast := fixture(t, "meta-fast.mp4", append(args, "-movflags", "+faststart")...)
	slow := fixture(t, "meta-slow.mp4", args...)
	for _, p := range []string{fast, slow} {
		r, ok := HeaderMeta(p, filepath.Base(p), vfs.KindVideo)
		if !ok {
			t.Fatalf("%s: header parse failed", filepath.Base(p))
		}
		if !nearVal(r.Duration, 6, 0.2) {
			t.Fatalf("%s: duration %v", filepath.Base(p), r.Duration)
		}
		if r.Width != 640 || r.Height != 360 {
			t.Fatalf("%s: %dx%d", filepath.Base(p), r.Width, r.Height)
		}
		// Cross-check with ffprobe so the parser cannot drift from reality.
		fi := stat(t, p)
		mi, err := env.svc.Probe(context.Background(), p, fi.ModTime(), fi.Size())
		if err != nil {
			t.Fatal(err)
		}
		if !nearVal(r.Duration, mi.Duration, 0.05) {
			t.Fatalf("%s: header %v vs probe %v", filepath.Base(p), r.Duration, mi.Duration)
		}
	}
}

// TestHeaderMetaMKV checks the EBML walk against ffprobe.
func TestHeaderMetaMKV(t *testing.T) {
	env := newEnv(t, nil)
	p := movieMKV(t) // 60 s, 1280x720, srt + two ac3 tracks
	r, ok := HeaderMeta(p, filepath.Base(p), vfs.KindVideo)
	if !ok {
		t.Fatal("header parse failed")
	}
	if !nearVal(r.Duration, 60, 0.2) {
		t.Fatalf("duration %v", r.Duration)
	}
	if r.Width != 1280 || r.Height != 720 {
		t.Fatalf("%dx%d", r.Width, r.Height)
	}
	fi := stat(t, p)
	mi, err := env.svc.Probe(context.Background(), p, fi.ModTime(), fi.Size())
	if err != nil {
		t.Fatal(err)
	}
	if !nearVal(r.Duration, mi.Duration, 0.1) {
		t.Fatalf("header %v vs probe %v", r.Duration, mi.Duration)
	}
}

// TestHeaderMetaImage checks image headers, including formats that need the
// full decoder fallback.
func TestHeaderMetaImage(t *testing.T) {
	jpg := fixture(t, "meta.jpg", "-f", "lavfi", "-i", "testsrc2=size=800x600", "-frames:v", "1", "-q:v", "3")
	png := fixture(t, "meta.png", "-f", "lavfi", "-i", "testsrc2=size=320x240", "-frames:v", "1")
	for _, c := range []struct {
		path string
		w, h int
	}{{jpg, 800, 600}, {png, 320, 240}} {
		r, ok := HeaderMeta(c.path, filepath.Base(c.path), vfs.KindImage)
		if !ok {
			t.Fatalf("%s: header parse failed", filepath.Base(c.path))
		}
		if r.Width != c.w || r.Height != c.h || r.Duration != 0 {
			t.Fatalf("%s: %+v", filepath.Base(c.path), r)
		}
	}
}

// TestHeaderMetaUnknown: a format the parser does not handle reports !ok so
// the caller queues ffprobe.
func TestHeaderMetaUnknown(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.mp4")
	os.WriteFile(p, []byte("not a video at all"), 0o644)
	if _, ok := HeaderMeta(p, "x.mp4", vfs.KindVideo); ok {
		t.Fatal("garbage parsed as mp4")
	}
}

// TestFillListingMeta caches in memory and reports pending for files that need
// ffprobe.
func TestFillListingMeta(t *testing.T) {
	env := newEnv(t, nil)
	mp4 := fixture(t, "fill.mp4", "-f", "lavfi", "-i", "testsrc2=size=320x180:duration=3:rate=25",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p")
	now := time.Now()
	entries := []vfs.Entry{
		{Name: "fill.mp4", Path: "/b/fill.mp4", Kind: vfs.KindVideo, Size: stat(t, mp4).Size(), ModTime: now, Thumb: "d-fill"},
		{Name: "sub", Path: "/b/sub", IsDir: true, Kind: vfs.KindDir},
	}
	env.svc.FillListingMeta(entries, []string{mp4, filepath.Dir(mp4)}, true)
	if entries[0].Duration < 2.9 || entries[0].Duration > 3.1 {
		t.Fatalf("duration %v", entries[0].Duration)
	}
	if entries[0].Width != 320 || entries[0].Height != 180 {
		t.Fatalf("%dx%d", entries[0].Width, entries[0].Height)
	}
	if entries[0].MetaPending {
		t.Fatal("mp4 must not be pending")
	}
	if entries[1].Duration != 0 {
		t.Fatal("dir got a duration")
	}

	// Second call hits the memo; the record must survive with the same values.
	entries2 := []vfs.Entry{{Name: "fill.mp4", Path: "/b/fill.mp4", Kind: vfs.KindVideo, Size: entries[0].Size, ModTime: now, Thumb: "d-fill"}}
	env.svc.FillListingMeta(entries2, []string{mp4}, true)
	if entries2[0].Duration != entries[0].Duration || entries2[0].Width != 320 {
		t.Fatalf("memo miss: %+v", entries2[0])
	}
}
