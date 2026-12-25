package config

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// Runtime options used to live in the database and were edited from the admin
// UI. They are rarely changed, so they are part of the configuration file now
// and take effect after a restart.

// ServiceSettings controls the protocol services.
type ServiceSettings struct {
	WebDAVEnabled bool `yaml:"webdav_enabled"`
	// S3Enabled serves the S3-compatible API under /s3 on the main HTTP port.
	S3Enabled    bool   `yaml:"s3_enabled"`
	SMBEnabled   bool   `yaml:"smb_enabled"`
	SMBPort      int    `yaml:"smb_port"`
	SMBWorkgroup string `yaml:"smb_workgroup"`
}

// TranscodeSettings controls ffmpeg based HLS transcoding.
type TranscodeSettings struct {
	Encoder        string `yaml:"encoder"`
	Preset         string `yaml:"preset"`
	MaxSessions    int    `yaml:"max_sessions"`
	SegmentSeconds int    `yaml:"segment_seconds"`
	// FastStartSeconds shortens the first segment of a transcode session so the
	// player shows frames sooner; the rest keeps segment_seconds, so quality and
	// the rest of the ladder are unaffected. 0 disables it.
	FastStartSeconds int `yaml:"fast_start_seconds"`
	// VAAPIDevice is the render node the h264_vaapi / hevc_vaapi encoders open.
	// The image ships Intel's iHD driver; the container needs the node passed
	// through (-v /dev/dri:/dev/dri or devices: in compose).
	VAAPIDevice string `yaml:"vaapi_device"`
}

// CacheSettings controls the preview / transcode caches. A TTL of 0 hours
// means "never expires": entries only go away when a bucket outgrows its cap.
type CacheSettings struct {
	ThumbTTLHours          int `yaml:"thumb_ttl_hours"`
	ThumbMaxMB             int `yaml:"thumb_max_mb"`
	TranscodeTTLHours      int `yaml:"transcode_ttl_hours"`
	TranscodeMaxMB         int `yaml:"transcode_max_mb"`
	CleanupIntervalMinutes int `yaml:"cleanup_interval_minutes"`
}

// SearchSettings controls the filename index.
type SearchSettings struct {
	ReindexIntervalMinutes int  `yaml:"reindex_interval_minutes"`
	Watch                  bool `yaml:"watch"`
}

// CDNSettings controls the CDN edge cache prewarm. The feature is enabled by
// setting Domain (usually from the environment, MLIST_CDN_DOMAIN): the server
// then walks the video files of every bucket and fetches them through the CDN
// domain, which makes Cloudflare store them on its edge nodes.
type CDNSettings struct {
	// Domain is the public CDN address, e.g. https://files.example.com. The
	// scheme may be omitted (https is assumed). Empty disables the feature.
	Domain string `yaml:"domain"`
	// Paths are the virtual paths to scan ("" or "/" means every bucket).
	Paths []string `yaml:"paths"`
	// MaxFileMB skips videos larger than this. Cloudflare does not cache a
	// single object above 512 MB, so warming such files is pointless.
	MaxFileMB int `yaml:"max_file_mb"`
	// Schedule is the daily time window (server local time) during which the
	// warmer may run, e.g. "01:00-06:00". Outside it nothing is fetched, so a
	// long pass is paused at the window end and resumes the next night.
	Schedule string `yaml:"schedule"`
	// Concurrency is the number of files warmed in parallel.
	Concurrency int `yaml:"concurrency"`
	// DoH is the DNS-over-HTTPS JSON endpoint used to enumerate the CDN edge
	// nodes. The default is Tencent's doh.pub.
	DoH string `yaml:"doh"`
	// IncludeIPv6 also warms the AAAA addresses of the CDN domain.
	IncludeIPv6 bool `yaml:"include_ipv6"`
	// TimeoutMinutes bounds a single file download.
	TimeoutMinutes int `yaml:"timeout_minutes"`
	// StartDelaySeconds postpones the first pass so the server is listening
	// before the CDN tries to reach it.
	StartDelaySeconds int `yaml:"start_delay_seconds"`
}

func defaultCDNSettings() CDNSettings {
	return CDNSettings{
		Paths: []string{"/"}, MaxFileMB: 512, Schedule: "01:00-06:00", Concurrency: 2,
		DoH: "https://doh.pub/dns-query", TimeoutMinutes: 30, StartDelaySeconds: 30,
	}
}

// Enabled reports whether a CDN domain is configured.
func (c *CDNSettings) Enabled() bool { return c.Domain != "" }

func defaultServiceSettings() ServiceSettings {
	return ServiceSettings{WebDAVEnabled: true, S3Enabled: true, SMBEnabled: false, SMBPort: 445, SMBWorkgroup: "WORKGROUP"}
}

func defaultTranscodeSettings() TranscodeSettings {
	return TranscodeSettings{Encoder: "libx264", Preset: "veryfast", MaxSessions: 2, SegmentSeconds: 6,
		FastStartSeconds: 2, VAAPIDevice: "/dev/dri/renderD128"}
}

func defaultCacheSettings() CacheSettings {
	return CacheSettings{ThumbTTLHours: 0, ThumbMaxMB: 2048, TranscodeTTLHours: 0, TranscodeMaxMB: 20480, CleanupIntervalMinutes: 30}
}

func defaultSearchSettings() SearchSettings {
	return SearchSettings{ReindexIntervalMinutes: 60, Watch: true}
}

var validEncoders = map[string]bool{"libx264": true, "h264_videotoolbox": true, "h264_nvenc": true, "h264_qsv": true, "h264_vaapi": true}
var validPresets = map[string]bool{"ultrafast": true, "superfast": true, "veryfast": true, "faster": true, "fast": true, "medium": true}

func clamp(v *int, lo, hi, def int) {
	if *v < lo || *v > hi {
		*v = def
	}
}

// Normalize clamps every runtime option into a sane range, falling back to the
// default when a value is missing (zero) or out of range. It is applied after
// loading the file, so a partial configuration file keeps working defaults.
func (s *ServiceSettings) Normalize() {
	d := defaultServiceSettings()
	clamp(&s.SMBPort, 1, 65535, d.SMBPort)
	if s.SMBWorkgroup == "" {
		s.SMBWorkgroup = d.SMBWorkgroup
	}
}

func (t *TranscodeSettings) Normalize() {
	d := defaultTranscodeSettings()
	if !validEncoders[t.Encoder] {
		t.Encoder = d.Encoder
	}
	if !validPresets[t.Preset] {
		t.Preset = d.Preset
	}
	clamp(&t.MaxSessions, 1, 32, d.MaxSessions)
	clamp(&t.SegmentSeconds, 2, 20, d.SegmentSeconds)
	clamp(&t.FastStartSeconds, 0, 20, d.FastStartSeconds)
	if strings.TrimSpace(t.VAAPIDevice) == "" {
		t.VAAPIDevice = d.VAAPIDevice
	}
}

func (c *CacheSettings) Normalize() {
	d := defaultCacheSettings()
	// 0 is a valid TTL: keep the cache forever.
	clamp(&c.ThumbTTLHours, 0, 24*3650, d.ThumbTTLHours)
	clamp(&c.ThumbMaxMB, 16, 1<<22, d.ThumbMaxMB)
	clamp(&c.TranscodeTTLHours, 0, 24*3650, d.TranscodeTTLHours)
	clamp(&c.TranscodeMaxMB, 256, 1<<24, d.TranscodeMaxMB)
	clamp(&c.CleanupIntervalMinutes, 1, 24*60, d.CleanupIntervalMinutes)
}

func (s *SearchSettings) Normalize() {
	clamp(&s.ReindexIntervalMinutes, 0, 7*24*60, defaultSearchSettings().ReindexIntervalMinutes)
}

// ScheduleWindow returns the warming window as minutes after midnight (start
// and end differ; an overnight window has start > end).
func (c *CDNSettings) ScheduleWindow() (int, int) {
	if start, end, ok := parseSchedule(c.Schedule); ok {
		return start, end
	}
	start, end, _ := parseSchedule(defaultCDNSettings().Schedule)
	return start, end
}

// parseClock parses "HH:MM" (or "H") into minutes after midnight.
func parseClock(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	hh, mm := s, "0"
	if i := strings.IndexByte(s, ':'); i >= 0 {
		hh, mm = s[:i], s[i+1:]
	}
	h, err1 := strconv.Atoi(strings.TrimSpace(hh))
	m, err2 := strconv.Atoi(strings.TrimSpace(mm))
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// parseSchedule parses "01:00-06:00". A zero-length window is rejected.
func parseSchedule(s string) (int, int, bool) {
	a, b, ok := strings.Cut(s, "-")
	if !ok {
		return 0, 0, false
	}
	start, ok1 := parseClock(a)
	end, ok2 := parseClock(b)
	if !ok1 || !ok2 || start == end {
		return 0, 0, false
	}
	return start, end, true
}

func formatClock(minutes int) string {
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

// Normalize cleans the CDN settings: a missing scheme defaults to https, a
// trailing slash is dropped, the scan paths are canonicalised and the
// schedule is validated.
func (c *CDNSettings) Normalize() {
	d := defaultCDNSettings()
	domain := strings.TrimSpace(c.Domain)
	if domain != "" {
		if !strings.Contains(domain, "://") {
			domain = "https://" + domain
		}
		domain = strings.TrimRight(domain, "/")
	}
	c.Domain = domain
	if len(c.Paths) == 0 {
		c.Paths = d.Paths
	}
	paths := make([]string, 0, len(c.Paths))
	seen := map[string]bool{}
	for _, p := range c.Paths {
		p = vfs.CleanPath(p)
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	c.Paths = paths
	clamp(&c.MaxFileMB, 0, 1<<20, d.MaxFileMB)
	clamp(&c.Concurrency, 1, 16, d.Concurrency)
	if start, end, ok := parseSchedule(c.Schedule); ok {
		c.Schedule = formatClock(start) + "-" + formatClock(end)
	} else {
		c.Schedule = d.Schedule
	}
	if strings.TrimSpace(c.DoH) == "" {
		c.DoH = d.DoH
	}
	clamp(&c.TimeoutMinutes, 1, 24*60, d.TimeoutMinutes)
	clamp(&c.StartDelaySeconds, 0, 24*3600, d.StartDelaySeconds)
}
