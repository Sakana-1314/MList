package media

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strings"
	"time"
)

// hasEncoder reports whether the ffmpeg binary was built with encoder name.
// The list is read once from `ffmpeg -encoders`.
func (s *Service) hasEncoder(name string) bool {
	s.encodersOnce.Do(func() {
		s.encoders = map[string]bool{}
		if !s.hasFFmpeg {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, s.ffmpeg, "-hide_banner", "-encoders").Output()
		if err != nil {
			return
		}
		sc := bufio.NewScanner(bytes.NewReader(out))
		for sc.Scan() {
			// Lines look like " V....D libx264  libx264 H.264 / AVC ...".
			f := strings.Fields(sc.Text())
			if len(f) >= 2 && len(f[0]) == 6 && f[0][0] == 'V' {
				s.encoders[f[1]] = true
			}
		}
	})
	return s.encoders[name]
}

// CanEncodeHEVC reports whether this server can produce HEVC segments.
func (s *Service) CanEncodeHEVC() bool {
	return s.hasFFmpeg && (s.hasEncoder("libx265") || s.hasEncoder(encoderForCodec(s.transcode.Encoder, CodecH265)))
}

// DefaultCodec is the codec used when a request does not name one. Transcoding
// only produces HEVC: it halves the bitrate at the same quality, which matters
// both for playback and for the CDN cache budget.
func (s *Service) DefaultCodec() string { return CodecH265 }

// Codecs lists the output codecs transcode sessions can produce. HEVC is the
// only one offered; a server without an HEVC encoder simply cannot transcode.
func (s *Service) Codecs() []string {
	if s.CanEncodeHEVC() {
		return []string{CodecH265}
	}
	return []string{}
}
