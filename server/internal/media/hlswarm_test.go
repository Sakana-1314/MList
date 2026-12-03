package media

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHLSWarmTargetsPersistOutput covers the index that keeps transcoded output
// warmable after a restart: HLSWarmTargets lists the segments already on disk.
func TestHLSWarmTargetsPersistOutput(t *testing.T) {
	if testing.Short() {
		t.Skip("long")
	}
	env := hlsEnv(t, hlsSettings{})
	src := movieMKV(t)
	se := createSession(t, env, 1, src, "480p", 0)
	out := t.TempDir()
	// Produce two segments.
	for i := 0; i < 2; i++ {
		fetch(t, env, se, 1, i, out)
	}
	targets := env.svc.HLSWarmTargets()
	if len(targets) != 1 || targets[0].ID != se.ID || targets[0].VPath != se.VPath {
		t.Fatalf("targets = %+v", targets)
	}
	if len(targets[0].Segments) != 2 || targets[0].Segments[0].Size <= 0 || targets[0].Segments[1].Index != 1 {
		t.Fatalf("segments = %+v", targets[0].Segments)
	}

	version, ok := env.svc.HLSVersion(se.ID)
	if !ok || version == "" {
		t.Fatalf("version = %q ok=%v", version, ok)
	}
	// The signed playlist is renderable from the persisted metadata alone, and
	// its segment URLs are the signed ones.
	pl, err := env.svc.SignedPlaylist(se.ID, "v="+version+"&s=sig")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pl, "#EXTM3U") || !strings.Contains(pl, "0.ts?v="+version+"&s=sig") || !strings.Contains(pl, "1.ts?v="+version+"&s=sig") {
		t.Fatalf("playlist = %s", pl)
	}
	if p, ok := env.svc.SegmentFile(se.ID, 0); !ok || !exists(p) {
		t.Fatalf("cached segment 0 not found: %q %v", p, ok)
	}
	if n, ok := env.svc.SegmentFile(se.ID, se.NSeg); ok {
		t.Fatalf("unproduced segment reported as cached: %q", n)
	}

	// A fresh service over the same cache dir sees the session again.
	reopened := New(env.svc.ffmpeg, env.svc.ffprobe, env.svc.cache, env.svc.transcode)
	t.Cleanup(reopened.Close)
	if targets := reopened.HLSWarmTargets(); len(targets) != 1 || len(targets[0].Segments) != 2 {
		t.Fatalf("reopened targets = %+v", targets)
	}
	if _, ok := reopened.HLSVersion(se.ID); !ok {
		t.Fatal("reopened index lost the session version")
	}

	// Evicting the directory drops the metadata.
	env.svc.forgetHLS(se.ID)
	if targets := env.svc.HLSWarmTargets(); len(targets) != 0 {
		t.Fatalf("targets after forget = %+v", targets)
	}
	if _, err := os.Stat(filepath.Join(env.svc.cache.BucketDir("transcode"), se.ID)); err != nil {
		t.Fatal(err) // forgetting must not delete the files itself
	}
}
