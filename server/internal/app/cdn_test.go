package app

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sakana-1314/MList/server/internal/config"
)

// TestCDNRawRoute covers the permanent signed URL handed out for videos: it
// lives on the normal raw-file route (the whole site is served through the
// CDN), needs no credentials, and is publicly cacheable.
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
	if !strings.HasPrefix(cdnURL, "https://cdn.example.test/api/v1/fs/raw?") {
		t.Fatalf("cdn_url = %q", cdnURL)
	}
	u, err := url.Parse(cdnURL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(u.RawQuery, "path=%2F%E5%8F%AA%E8%AF%BB%2Fclip.mkv") {
		t.Fatalf("cdn_url path = %q", u.RawQuery)
	}

	// The URL is fetched without any credential: the signature is the
	// credential, and the response must allow the edge cache to store it.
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
	// The real file name comes from the header, not the URL.
	if cd := rec.Header().Get("Content-Disposition"); !strings.Contains(cd, "clip.mkv") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
	// Range requests are served from the same immutable URL.
	rec = e.do("GET", u.RequestURI(), "", nil, withHeader("Range", "bytes=0-3"))
	expect(t, rec, 206)
	if rec.Body.String() != body[:4] {
		t.Fatalf("range body = %q", rec.Body.String())
	}
	rec = e.do("HEAD", u.RequestURI(), "", nil)
	expect(t, rec, 200)

	// Without a valid signature the route is still protected.
	bad := *u
	vals := bad.Query()
	vals.Set("s", "bogus")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 401)
	vals = u.Query()
	vals.Set("v", "0-0")
	bad.RawQuery = vals.Encode()
	expect(t, e.do("GET", bad.RequestURI(), "", nil), 401)
	expect(t, e.do("GET", u.Path+"?path="+q("/只读/clip.mkv"), "", nil), 401)
	// A logged-in user still gets the normal private response.
	rec = e.do("GET", bad.RequestURI(), alice, nil)
	expect(t, rec, 200)
	if cc := rec.Header().Get("Cache-Control"); strings.Contains(cc, "public") {
		t.Fatalf("authenticated response is publicly cacheable: %q", cc)
	}

	// Non-video files have no CDN URL.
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

	// Admin status reports the configured domain and schedule.
	rec = e.do("GET", "/api/v1/admin/cdn", e.admin, nil)
	expect(t, rec, 200)
	if st := decode[obj](t, rec); st["enabled"] != true || st["domain"] != "https://cdn.example.test" {
		t.Fatalf("admin status = %+v", st)
	}
}
