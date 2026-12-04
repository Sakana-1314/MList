package media

import (
	"encoding/binary"
	"image"
	"math"
	"os"

	"github.com/Sakana-1314/MList/server/internal/vfs"
)

// headerReadLimit bounds how much of a file the in-process header parser reads.
// MP4/MOV keep moov at the start (faststart) or at the end; both fit within this
// window, and a container whose metadata is larger falls back to ffprobe.
const headerReadLimit = 16 << 20

// headerMeta reads duration and resolution straight out of the container or
// image header. It returns ok=false when the format is not understood, so the
// caller can queue the file for ffprobe.
func headerMeta(real, name, kind string) (MetaRecord, bool) {
	switch kind {
	case vfs.KindImage:
		switch vfs.Ext(name) {
		case "jpg", "jpeg", "jfif", "png", "gif", "webp", "bmp", "tif", "tiff",
			"dng", "cr2", "nef", "arw", "raf", "orf", "rw2":
			// Standard formats and TIFF-based RAW files: the decoder only reads
			// the header/IFD, never the pixel data.
			if cfg, err := decodeConfig(real); err == nil && cfg.Width > 0 && cfg.Height > 0 {
				return MetaRecord{Width: cfg.Width, Height: cfg.Height}, true
			}
		case "heic", "heif", "avif", "cr3":
			// ISO-BMFF stills: the primary image size lives in an ispe box (or,
			// for CR3, in the regular video track header).
			if r, ok := isobmffImage(real); ok {
				return r, true
			}
		}
	case vfs.KindVideo:
		switch vfs.Ext(name) {
		case "mp4", "m4v", "mov":
			if r, ok := mp4Meta(real); ok {
				return r, true
			}
		case "mkv", "webm", "mka":
			if r, ok := matroskaMeta(real); ok {
				return r, true
			}
		}
	}
	return MetaRecord{}, false
}

// HeaderMeta is the exported fast path, used by tests and callers that already
// know they hold a media file.
func HeaderMeta(real, name, kind string) (MetaRecord, bool) { return headerMeta(real, name, kind) }

func decodeConfig(real string) (image.Config, error) {
	f, err := os.Open(real)
	if err != nil {
		return image.Config{}, err
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	return cfg, err
}

// ---------- ISO-BMFF (MP4 / MOV / M4V / HEIC / CR3) ----------

// isoReader walks ISO base media file format boxes by reading box headers
// directly from the file, so a 4 GiB mdat is never loaded.
type isoReader struct{ f *os.File }

type isoBox struct {
	typ  string
	off  int64 // box start
	body int64 // first byte of the body
	end  int64 // box end (exclusive)
}

// top returns the top-level boxes, stopping at the first box that is truncated
// because it extends past the read limit.
func (r isoReader) top(size int64) ([]isoBox, error) {
	var out []isoBox
	off := int64(0)
	for off+8 <= size {
		b, next, err := r.boxAt(off)
		if err != nil {
			return out, err
		}
		out = append(out, b)
		off = next
		if off > size {
			break
		}
	}
	return out, nil
}

// boxAt reads the box header at off.
func (r isoReader) boxAt(off int64) (isoBox, int64, error) {
	hdr := make([]byte, 16)
	n, err := r.f.ReadAt(hdr[:8], off)
	if err != nil && n < 8 {
		return isoBox{}, off, err
	}
	size := int64(binary.BigEndian.Uint32(hdr[:4]))
	typ := string(hdr[4:8])
	body := off + 8
	if size == 1 {
		n, err := r.f.ReadAt(hdr[8:16], off+8)
		if err != nil && n < 8 {
			return isoBox{}, off, err
		}
		size = int64(binary.BigEndian.Uint64(hdr[8:16]))
		body = off + 16
	} else if size == 0 {
		st, err := r.f.Stat()
		if err != nil {
			return isoBox{}, off, err
		}
		size = st.Size() - off
	}
	if size < body-off {
		return isoBox{}, off, errInvalidBox(typ)
	}
	return isoBox{typ: typ, off: off, body: body, end: off + size}, body + (size - (body - off)), nil
}

type errInvalidBox string

func (e errInvalidBox) Error() string { return "invalid box " + string(e) }

// children walks the boxes inside parent, stopping at the read limit.
func (r isoReader) children(parent isoBox) ([]isoBox, error) {
	var out []isoBox
	off := parent.body
	for off+8 <= parent.end {
		b, next, err := r.boxAt(off)
		if err != nil {
			return out, err
		}
		if b.end > parent.end {
			return out, errInvalidBox(b.typ)
		}
		out = append(out, b)
		off = next
	}
	return out, nil
}

func (r isoReader) find(parent isoBox, typ string) (isoBox, bool) {
	kids, _ := r.children(parent)
	for _, b := range kids {
		if b.typ == typ {
			return b, true
		}
	}
	return isoBox{}, false
}

// mp4Meta reads duration from moov/mvhd and resolution from the first video
// track header (tkhd) with a non-zero display size.
//
// moov is normally near the start (faststart) but camera and NLE output often
// leave it at the end; the tail is searched for the moov header in that case.
func mp4Meta(real string) (MetaRecord, bool) {
	f, err := os.Open(real)
	if err != nil {
		return MetaRecord{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return MetaRecord{}, false
	}
	r := isoReader{f: f}
	size := st.Size()

	var moov isoBox
	found := false
	if boxes, err := r.top(size); err == nil {
		for _, b := range boxes {
			if b.typ == "moov" {
				moov, found = b, true
				break
			}
		}
	}
	if !found {
		moov, found = tailMoov(f, size)
	}
	if !found || moov.end-moov.off > headerReadLimit {
		return MetaRecord{}, false
	}
	var out MetaRecord
	got := false
	kids, _ := r.children(moov)
	for _, b := range kids {
		switch b.typ {
		case "mvhd":
			if d, ok := mvhdDuration(f, b); ok {
				out.Duration, got = d, true
			}
		case "trak":
			if out.Width == 0 {
				if w, h, ok := tkhdSize(r, b); ok {
					out.Width, out.Height, got = w, h, true
				}
			}
		}
	}
	return out, got
}

// tailMoov is the fallback for files whose top-level walk cannot reach moov:
// a writer that puts moov last (no faststart) is still found by the walk, which
// only reads 8-byte box headers, but a corrupt or truncated mdat can interrupt
// it. In that case the tail is scanned backwards for the "moov" four-character
// code and the enclosing size is validated.
func tailMoov(f *os.File, size int64) (isoBox, bool) {
	const chunk = 256 << 10
	buf := make([]byte, chunk)
	end := size
	for end > 0 && size-end < headerReadLimit {
		start := end - chunk
		if start < 0 {
			start = 0
		}
		n := int(end - start)
		if _, err := f.ReadAt(buf[:n], start); err != nil && n == 0 {
			return isoBox{}, false
		}
		b := buf[:n]
		for i := len(b) - 8; i >= 4; i-- {
			if b[i] != 'm' || b[i+1] != 'o' || b[i+2] != 'o' || b[i+3] != 'v' {
				continue
			}
			boxStart := i - 4
			boxSize := int64(binary.BigEndian.Uint32(b[boxStart:]))
			off := start + int64(boxStart)
			if boxSize >= 8 && off+boxSize <= size {
				return isoBox{typ: "moov", off: off, body: off + 8, end: off + boxSize}, true
			}
		}
		if start == 0 {
			break
		}
		end = start + 8 // overlap so a marker split across chunks is still seen
	}
	return isoBox{}, false
}
func mvhdDuration(f *os.File, b isoBox) (float64, bool) {
	body := make([]byte, 32)
	n, _ := f.ReadAt(body, b.body)
	if n < 20 {
		return 0, false
	}
	var timescale uint32
	var dur uint64
	if body[0] == 1 {
		if n < 32 {
			return 0, false
		}
		timescale = binary.BigEndian.Uint32(body[20:24])
		dur = binary.BigEndian.Uint64(body[24:32])
	} else {
		timescale = binary.BigEndian.Uint32(body[12:16])
		dur = uint64(binary.BigEndian.Uint32(body[16:20]))
	}
	if timescale == 0 || dur == 0 {
		return 0, false
	}
	return float64(dur) / float64(timescale), true
}

func tkhdSize(r isoReader, trak isoBox) (int, int, bool) {
	tk, ok := r.find(trak, "tkhd")
	if !ok {
		return 0, 0, false
	}
	hdr := make([]byte, 8)
	if n, _ := r.f.ReadAt(hdr, tk.body); n < 4 {
		return 0, 0, false
	}
	var off int64
	if hdr[0] == 1 {
		off = tk.body + 88
	} else {
		off = tk.body + 76
	}
	wh := make([]byte, 8)
	if n, _ := r.f.ReadAt(wh, off); n < 8 {
		return 0, 0, false
	}
	// Width and height are 16.16 fixed point.
	w := int(binary.BigEndian.Uint32(wh[:4]) >> 16)
	h := int(binary.BigEndian.Uint32(wh[4:]) >> 16)
	if w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return w, h, true
}

// isobmffImage reads the largest ispe (image spatial extent) box under
// meta/iprp/ipco. HEIC and AVIF store the primary image size there; CR3 puts it
// in a regular video track, which mp4Meta already handles.
func isobmffImage(real string) (MetaRecord, bool) {
	// HEIC/AVIF come first: they have no moov, and looking for one would make
	// mp4Meta scan the tail of a large mdat for nothing. CR3 does have a moov,
	// so it falls through to the video track header below.
	if r, ok := ispeSize(real); ok {
		return r, true
	}
	if r, ok := mp4Meta(real); ok && r.Width > 0 {
		r.Duration = 0
		return r, true
	}
	return MetaRecord{}, false
}

// ispeSize reads the largest ispe (image spatial extent) box under
// meta/iprp/ipco: the primary image size in HEIC/AVIF.
func ispeSize(real string) (MetaRecord, bool) {
	f, err := os.Open(real)
	if err != nil {
		return MetaRecord{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return MetaRecord{}, false
	}
	r := isoReader{f: f}
	boxes, err := r.top(st.Size())
	if err != nil && len(boxes) == 0 {
		return MetaRecord{}, false
	}
	var w, h, best int
	var walk func(parent isoBox, depth int)
	walk = func(parent isoBox, depth int) {
		if depth > 8 {
			return
		}
		kids, _ := r.children(parent)
		for _, b := range kids {
			switch b.typ {
			case "ispe":
				buf := make([]byte, 12)
				if n, _ := f.ReadAt(buf, b.body); n == 12 {
					iw := int(binary.BigEndian.Uint32(buf[4:8]))
					ih := int(binary.BigEndian.Uint32(buf[8:12]))
					if iw > 0 && ih > 0 && iw*ih > best {
						w, h, best = iw, ih, iw*ih
					}
				}
			case "meta", "iprp", "ipco":
				p := b
				if b.typ == "meta" {
					// meta is a FullBox: 4 bytes of version/flags precede its
					// children.
					p.body += 4
				}
				walk(p, depth+1)
			}
		}
	}
	for _, b := range boxes {
		if b.typ == "meta" {
			p := b
			p.body += 4
			walk(p, 0)
			break
		}
	}
	if w > 0 && h > 0 {
		return MetaRecord{Width: w, Height: h}, true
	}
	return MetaRecord{}, false
}

// ---------- Matroska / WebM ----------

const (
	ebmlSegment     = 0x18538067
	ebmlInfo        = 0x1549A966
	ebmlTimecodeScl = 0x2AD7B1
	ebmlDuration    = 0x4489
	ebmlTracks      = 0x1654AE6B
	ebmlTrackEntry  = 0xAE
	ebmlVideo       = 0xE0
	ebmlPixelWidth  = 0xB0
	ebmlPixelHeight = 0xBA
)

// readVint reads an EBML variable-length integer. keepMarker keeps the length
// marker bits, which element IDs include and sizes exclude.
func readVint(b []byte, pos int, keepMarker bool) (val uint64, n int, ok bool) {
	if pos >= len(b) {
		return 0, 0, false
	}
	first := b[pos]
	if first == 0 {
		return 0, 0, false
	}
	length := 1
	mask := byte(0x80)
	for mask > 0 && first&mask == 0 {
		mask >>= 1
		length++
	}
	if length > 8 || pos+length > len(b) {
		return 0, 0, false
	}
	if keepMarker {
		val = uint64(first)
	} else {
		val = uint64(first &^ mask)
	}
	for i := 1; i < length; i++ {
		val = val<<8 | uint64(b[pos+i])
	}
	if !keepMarker {
		allOnes := true
		for i := 0; i < length; i++ {
			if b[pos+i] != 0xFF {
				allOnes = false
				break
			}
		}
		if allOnes {
			return math.MaxUint64, length, true // unknown size
		}
	}
	return val, length, true
}

type mkvInfo struct {
	duration float64
	scale    uint64
	width    int
	height   int
	hasDur   bool
}

// matroskaMeta walks the EBML tree of the first 16 MiB. Info and Tracks precede
// the clusters in every normal file, so a prefix read suffices.
func matroskaMeta(real string) (MetaRecord, bool) {
	f, err := os.Open(real)
	if err != nil {
		return MetaRecord{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return MetaRecord{}, false
	}
	n := st.Size()
	if n > headerReadLimit {
		n = headerReadLimit
	}
	buf := make([]byte, n)
	if _, err := f.ReadAt(buf, 0); err != nil && n == 0 {
		return MetaRecord{}, false
	}
	if len(buf) < 16 {
		return MetaRecord{}, false
	}
	info := mkvInfo{scale: 1000000} // default TimecodeScale is 1 ms
	// Skip the EBML header element.
	pos := 0
	if id, ln, ok := readVint(buf, pos, true); ok && id == 0x1A45DFA3 {
		if sz, sn, ok := readVint(buf, pos+ln, false); ok && sz != math.MaxUint64 {
			pos += ln + sn + int(sz)
		}
	}
	if pos+8 > len(buf) {
		return MetaRecord{}, false
	}
	if id, ln, ok := readVint(buf, pos, true); !ok || id != ebmlSegment {
		return MetaRecord{}, false
	} else if _, sn, ok := readVint(buf, pos+ln, false); !ok {
		return MetaRecord{}, false
	} else {
		pos += ln + sn
	}
	for pos+2 <= len(buf) && (!info.hasDur || info.width == 0) {
		id, ln, ok := readVint(buf, pos, true)
		if !ok {
			break
		}
		sz, sn, ok := readVint(buf, pos+ln, false)
		if !ok {
			break
		}
		body := pos + ln + sn
		end := len(buf)
		if sz != math.MaxUint64 && int64(body)+int64(sz) <= int64(len(buf)) {
			end = body + int(sz)
		}
		switch id {
		case ebmlInfo:
			walkMKVInfo(buf[body:end], &info)
		case ebmlTracks:
			walkMKVTracks(buf[body:end], &info)
		}
		if sz == math.MaxUint64 {
			break // cannot skip past an unknown-size element
		}
		pos = body + int(sz)
	}
	if !info.hasDur && info.width == 0 {
		return MetaRecord{}, false
	}
	out := MetaRecord{Width: info.width, Height: info.height}
	if info.hasDur && info.scale > 0 {
		out.Duration = info.duration * float64(info.scale) / 1e9
	}
	return out, true
}

func walkMKVInfo(b []byte, info *mkvInfo) {
	pos := 0
	for pos+2 <= len(b) {
		id, n, ok := readVint(b, pos, true)
		if !ok {
			return
		}
		sz, sn, ok := readVint(b, pos+n, false)
		if !ok || sz == math.MaxUint64 {
			return
		}
		body := pos + n + sn
		end := body + int(sz)
		if end > len(b) {
			return
		}
		switch id {
		case ebmlTimecodeScl:
			if v, ok := readUint(b[body:end]); ok {
				info.scale = v
			}
		case ebmlDuration:
			switch len(b[body:end]) {
			case 4:
				info.duration = float64(math.Float32frombits(binary.BigEndian.Uint32(b[body:end])))
				info.hasDur = true
			case 8:
				info.duration = math.Float64frombits(binary.BigEndian.Uint64(b[body:end]))
				info.hasDur = true
			}
		}
		pos = end
	}
}

func walkMKVTracks(b []byte, info *mkvInfo) {
	pos := 0
	for pos+2 <= len(b) {
		id, n, ok := readVint(b, pos, true)
		if !ok {
			return
		}
		sz, sn, ok := readVint(b, pos+n, false)
		if !ok || sz == math.MaxUint64 {
			return
		}
		body := pos + n + sn
		end := body + int(sz)
		if end > len(b) {
			return
		}
		if id == ebmlTrackEntry {
			walkMKVTrackEntry(b[body:end], info)
		}
		pos = end
	}
}

func walkMKVTrackEntry(b []byte, info *mkvInfo) {
	pos := 0
	for pos+2 <= len(b) {
		id, n, ok := readVint(b, pos, true)
		if !ok {
			return
		}
		sz, sn, ok := readVint(b, pos+n, false)
		if !ok || sz == math.MaxUint64 {
			return
		}
		body := pos + n + sn
		end := body + int(sz)
		if end > len(b) {
			return
		}
		if id == ebmlVideo {
			walkMKVVideo(b[body:end], info)
		}
		pos = end
	}
}

func walkMKVVideo(b []byte, info *mkvInfo) {
	pos := 0
	for pos+2 <= len(b) {
		id, n, ok := readVint(b, pos, true)
		if !ok {
			return
		}
		sz, sn, ok := readVint(b, pos+n, false)
		if !ok || sz == math.MaxUint64 {
			return
		}
		body := pos + n + sn
		end := body + int(sz)
		if end > len(b) {
			return
		}
		switch id {
		case ebmlPixelWidth:
			if v, ok := readUint(b[body:end]); ok && info.width == 0 {
				info.width = int(v)
			}
		case ebmlPixelHeight:
			if v, ok := readUint(b[body:end]); ok && info.height == 0 {
				info.height = int(v)
			}
		}
		pos = end
	}
}

func readUint(b []byte) (uint64, bool) {
	if len(b) == 0 || len(b) > 8 {
		return 0, false
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return v, true
}
