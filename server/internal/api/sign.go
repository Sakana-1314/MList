package api

import "github.com/Sakana-1314/MList/server/internal/vfs"

// signEntry fills in the preview signature and, for videos, the permanent CDN
// URL. The digest -> file mapping is registered by vfs when the digest is
// computed (see onDigest), so this only needs the digest itself and never sees
// a real path.
//
// Share listings use signEntryThumb instead: their paths are relative to the
// shared folder, so a CDN URL built from them would point at the wrong place.
func (a *API) signEntry(e *vfs.Entry) {
	if e.Thumb != "" {
		e.ThumbSig = a.Auth.ThumbSignature(e.Thumb)
	}
	// Video entries also carry a permanent CDN URL so the web player can use
	// the warmed edge copies instead of the origin.
	if !e.IsDir && e.Kind == vfs.KindVideo && a.CDN != nil {
		if u, ok := a.CDN.FileURL(e.Path, e.Name, e.Size, e.ModTime); ok {
			e.CDNURL = u
		}
	}
}

func (a *API) signEntries(entries []vfs.Entry) {
	for i := range entries {
		a.signEntry(&entries[i])
	}
}

// signEntryThumb only signs the preview digest.
func (a *API) signEntryThumb(e *vfs.Entry) {
	if e.Thumb != "" {
		e.ThumbSig = a.Auth.ThumbSignature(e.Thumb)
	}
}

func (a *API) signEntriesThumb(entries []vfs.Entry) {
	for i := range entries {
		a.signEntryThumb(&entries[i])
	}
}
