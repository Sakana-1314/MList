package store

import (
	"testing"
	"time"
)

func TestMediaMetaRoundTrip(t *testing.T) {
	st, _ := openTest(t)
	rows := []MediaMeta{
		{Digest: "d1", Duration: 12.5, Width: 1920, Height: 1080},
		{Digest: "d2", Failed: true},
	}
	if err := st.SaveMediaMeta(rows); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadMediaMeta([]string{"d1", "d2", "missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d rows", len(got))
	}
	if r := got["d1"]; r.Duration != 12.5 || r.Width != 1920 || r.Height != 1080 || r.Failed {
		t.Fatalf("d1: %+v", r)
	}
	if r := got["d2"]; !r.Failed {
		t.Fatalf("d2: %+v", r)
	}

	// Upsert replaces values in place (same primary key).
	if err := st.SaveMediaMeta([]MediaMeta{{Digest: "d1", Duration: 99, Width: 640, Height: 360}}); err != nil {
		t.Fatal(err)
	}
	got, _ = st.LoadMediaMeta([]string{"d1"})
	if r := got["d1"]; r.Duration != 99 || r.Width != 640 {
		t.Fatalf("upsert: %+v", r)
	}
}

func TestLoadMediaMetaChunking(t *testing.T) {
	st, _ := openTest(t)
	var rows []MediaMeta
	for i := 0; i < 1200; i++ {
		rows = append(rows, MediaMeta{Digest: digestOf(i), Width: i + 1})
	}
	if err := st.SaveMediaMeta(rows); err != nil {
		t.Fatal(err)
	}
	var digests []string
	for i := 0; i < 1200; i++ {
		digests = append(digests, digestOf(i))
	}
	got, err := st.LoadMediaMeta(digests)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1200 {
		t.Fatalf("got %d rows, want 1200", len(got))
	}
	if got[digestOf(1199)].Width != 1200 {
		t.Fatalf("last row: %+v", got[digestOf(1199)])
	}
}

func TestPruneMediaMeta(t *testing.T) {
	st, _ := openTest(t)
	if err := st.SaveMediaMeta([]MediaMeta{{Digest: "old"}, {Digest: "new"}}); err != nil {
		t.Fatal(err)
	}
	// Backdate one row.
	if err := st.db.Model(&MediaMeta{}).Where("digest = ?", "old").
		Update("updated_at", time.Now().AddDate(0, 0, -400)).Error; err != nil {
		t.Fatal(err)
	}
	n, err := st.PruneMediaMeta(time.Now().AddDate(0, 0, -180))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("pruned %d rows, want 1", n)
	}
	got, _ := st.LoadMediaMeta([]string{"old", "new"})
	if _, ok := got["old"]; ok {
		t.Fatal("old row survived prune")
	}
	if _, ok := got["new"]; !ok {
		t.Fatal("new row was pruned")
	}
}

func digestOf(i int) string {
	const hex = "0123456789abcdef"
	b := []byte("digest-0000000000")
	for k := len(b) - 1; k >= 7 && i > 0; k-- {
		b[k] = hex[i%16]
		i /= 16
	}
	return string(b)
}
