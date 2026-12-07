package switchlink

import (
	"bytes"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"slices"
	"strconv"
)

const maxCachedArtwork = 128

type titleArtwork struct {
	revision uint64
	pending  []string
	cached   []string
	images   map[string]image.Image
}

// TitleIcon returns cached artwork or schedules a request for this catalog revision.
func (s *Session) TitleIcon(revision uint64, id string) image.Image {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.connected() || !s.device.Artwork || revision != s.catalogResult {
		return nil
	}
	art := &s.artwork
	if icon, ok := art.images[id]; ok {
		return icon
	}
	if slices.Contains(art.pending, id) || !slices.ContainsFunc(s.titles, func(title Title) bool { return title.ID == id }) {
		return nil
	}
	if len(art.pending) == maxCachedArtwork {
		art.pending = slices.Delete(art.pending, 0, 1)
	}
	art.pending = append(art.pending, id)
	return nil
}

func (s *Session) reportArtwork(w http.ResponseWriter, r *http.Request) {
	revision, err := strconv.ParseUint(r.PathValue("revision"), 10, 64)
	id := r.PathValue("title")
	if err != nil || !validTitleID(id) {
		http.Error(w, "Invalid artwork request", http.StatusBadRequest)
		return
	}
	// A missing or malformed icon leaves the placeholder visible until the next catalog refresh.
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 0x20000))
	if err != nil {
		http.Error(w, "Could not read title artwork", http.StatusBadRequest)
		return
	}
	var icon image.Image
	if config, err := jpeg.DecodeConfig(bytes.NewReader(data)); err == nil &&
		config.Width > 0 && config.Width <= 512 && config.Height > 0 && config.Height <= 512 {
		icon, _ = jpeg.Decode(bytes.NewReader(data))
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	art := &s.artwork
	if index := slices.Index(art.pending, id); revision == s.catalogResult && index >= 0 {
		art.pending = slices.Delete(art.pending, index, index+1)
		if art.images == nil {
			art.images = make(map[string]image.Image)
		}
		art.images[id] = icon
		if icon != nil {
			if len(art.cached) == maxCachedArtwork {
				delete(art.images, art.cached[0])
				art.cached = art.cached[1:]
			}
			art.cached = append(art.cached, id)
			art.revision++
		}
	}
	w.WriteHeader(http.StatusNoContent)
}
