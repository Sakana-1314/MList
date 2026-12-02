package app

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sakana-1314/MList/server/internal/cdn"
	"github.com/Sakana-1314/MList/server/internal/config"
)

// TestCDNRawRoute covers the public CDN endpoint and the permanent link the
// listing hands out for videos.
func TestCDNRawRoute(t *testing.T) {
	e := newEnv(t, func(c *config.Config) { c.CDN.Domain = "https://cdn.example.test" })
	alice := e.alice()
	body := "fake video bytes"
	writeFile(t, filepath.Join(e.ro, "clip.mkv"), body)

	rec := e.do("GET", "/api/v1/fs/list?path="+q("/只读"), alice, nil)
	expect(t, rec, 200)
	list := decode[struct {
		Entries []struct {
			Name   string `json:"name"`
			Kind   string `json:"kind"`
			CDNURL string `json:"cdn_url"`
		} `json:"entries"`
	}](t, rec)
	cdnURL := ""
	for _, en := range list.Entries {
		if en.Name == "clip.mkv" {
			if en.Kind != "video" {
				t.Fatalf("clip.mkv kind = %q", en.Kind)
			}
			cdnURL = en.CDNURL
		}
	}
	if !strings.HasPrefix(cdnURL, "https://cdn.example.test/api/v1/cdn/raw/clip.mp4?") {
		t.Fatalf("cdn_url = %q", cdnURL)
	}
	u, err := url.Parse(cdnURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u.RawQuery, "path=%2F%E5%8F%AA%E8%AF%BB%2Fclip.mkv") {
		t.Fatalf("cdn_url path = %q", u.RawQuery)
	}

	// The URL works without any credential: the signature is the credential.
	rec = e.do("GET", u.RequestURI(), "", nil)
	expect(t, rec, 200)
	if rec.Body.String() != body {
		t.Fatalf("body = %q", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "public") || !strings.Contains(cc, "max-age") {
		t.Fatalf("Cache-Control = %q, the CDN would not cache this", cc)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "video") {
		t.Fatalf("Content-Type = %q", ct)
	}
	// Range requests are served from the same immutable URL.
	rec = e.do("GET", u.RequestURI(), "", nil, withHeader("Range", "bytes=0-3"))
	expect(t, rec, 206)
	if rec.Body.String() != body[:4] {
		t.Fatalf("range body = %q", rec.Body.String())
	}
	rec = e.do("HEAD", u.RequestURI(), "", nil)
	expect(t, rec, 200)

	// Tampering with the signature, path or version must fail.
	bad := *u
	vals := bad.Query()
	vals.Set("s", "bogus")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 403)
	vals = u.Query()
	vals.Set("v", "0-0")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 403)
	expect(t, e.do("GET", u.Path+"?", "", nil), 403)

	// Non-video files have no CDN URL and cannot be fetched through the route.
	writeFile(t, filepath.Join(e.ro, "note.txt"), "text")
	rec = e.do("GET", "/api/v1/fs/list?path="+q("/只读"), alice, nil)
	expect(t, rec, 200)
	for _, en := range decode[struct {
		Entries []struct {
			Name   string `json:"name"`
			CDNURL string `json:"cdn_url"`
		} `json:"entries"`
	}](t, rec).Entries {
		if en.Name == "note.txt" && en.CDNURL != "" {
			t.Fatalf("text file got a CDN URL: %q", en.CDNURL)
		}
	}
	fi, err := os.Stat(filepath.Join(e.ro, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	version := cdn.Version(fi.Size(), fi.ModTime())
	sig := e.a.auth.CDNSignature("/只读/note.txt", version)
	expect(t, e.do("GET", "/api/v1/cdn/raw/note.mp4?path="+q("/只读/note.txt")+"&v="+q(version)+"&s="+q(sig), "", nil), 404)

	// Admin status reports the configured domain.
	rec = e.do("GET", "/api/v1/admin/cdn", e.admin, nil)
	expect(t, rec, 200)
	if st := decode[obj](t, rec); st["enabled"] != true || st["domain"] != "https://cdn.example.test" {
		t.Fatalf("admin status = %+v", st)
	}
}
