package storage

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/media/thumbnail"
	"github.com/baalimago/kinoview/internal/model"
)

// handleImageItem by:
// 1. Checking if thumbnail exists
// 2. Adding thumbnail if it does
// 3. Creating thumbnail if it doesnt
//
// Exceptions: If the image is a thumbnail itself, then
// set the thumbnail to itself and return
func (s *store) handleImageItem(i *model.Item) error {
	if thumbnail.IsThumbnail(i.Path) {
		img, err := thumbnail.LoadImage(i.Path)
		if err != nil {
			return fmt.Errorf("load existing thumb: %w", err)
		}
		i.Thumbnail = img
		return nil
	}

	thumbPath := thumbnail.GetThumbnailPath(i.Path)
	if _, err := os.Stat(thumbPath); err == nil {
		img, thumbErr := thumbnail.LoadImage(thumbPath)
		if thumbErr != nil {
			return fmt.Errorf("load existing thumb: %w", thumbErr)
		}
		i.Thumbnail = img
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat thumb: %w", err)
	}

	img, err := thumbnail.CreateThumbnail(*i)
	if err != nil {
		return fmt.Errorf("create thumb: %w", err)
	}
	i.Thumbnail = img
	return nil
}

func (s *store) handleVideoItem(i *model.Item) error {
	if s.atMaxAttempts(*i) {
		ancli.Warnf("classification permanently skipped for %v: max attempts (%v) reached", i.Name, s.classificationMaxAttempts)
		return nil
	}
	if s.inBackoff(*i) {
		backoff := classificationBackoff(i.ClassificationAttempts)
		ancli.Noticef("classification backoff for %v: %v remaining", i.Name, (backoff - time.Since(i.ClassificationLastTry)).Round(time.Second))
		return nil
	}
	i.ClassificationAttempts++
	i.ClassificationLastTry = time.Now()
	i.ClassificationError = ""
	s.AddToClassificationQueue(*i)
	return nil
}

// handlePaginatedRequest by:
// 1. Verifying that Start is a positive number less than totalAm
// 2. Read start, am, mime, search from URL query parameters
// 3. Verify that start is a positive number less than totalAm
// 4. Set requested am to totalAm if it's larger
// 5. Return model.PaginatedRequest
func handlePaginatedRequest(
	totalAm int,
	r *http.Request,
) (model.PaginatedRequest, error) {
	if r == nil {
		return model.PaginatedRequest{}, fmt.Errorf("nil request")
	}
	startStr := r.URL.Query().Get("start")
	amStr := r.URL.Query().Get("am")
	if startStr == "" || amStr == "" {
		return model.PaginatedRequest{}, fmt.Errorf("missing start: '%v', or am: '%v'", startStr, amStr)
	}
	start, err := strconv.Atoi(startStr)
	if err != nil {
		return model.PaginatedRequest{},
			fmt.Errorf("invalid start: '%v', err is %w", startStr, err)
	}
	am, err := strconv.Atoi(amStr)
	if err != nil {
		return model.PaginatedRequest{},
			fmt.Errorf("invalid am: %w", err)
	}
	if start < 0 || start >= totalAm {
		return model.PaginatedRequest{},
			fmt.Errorf("invalid start: '%v'", startStr)
	}
	mime := r.URL.Query().Get("mime")
	search := r.URL.Query().Get("search")
	retAm := min(start+am, totalAm)
	return model.PaginatedRequest{
		Start:    start,
		Am:       retAm,
		MIMEType: mime,
		Search:   search,
	}, nil
}

// ListHandlerFunc returns a list of all available items in the gallery
func (s *store) ListHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.cacheMu.RLock()
		if s.cache == nil {
			s.cacheMu.RUnlock()
			http.Error(w, "store not initialized", http.StatusInternalServerError)
			return
		}
		paginatedRequest, err := handlePaginatedRequest(len(s.cache), r)
		if err != nil {
			s.cacheMu.RUnlock()
			http.Error(w, fmt.Sprintf("failed to handle paginated request: %v", err), http.StatusBadRequest)
			return
		}
		page := s.listPage(paginatedRequest)
		s.cacheMu.RUnlock()
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(model.PaginatedResponse[model.Item]{
			Total: page.total,
			Start: paginatedRequest.Start,
			End:   page.end,
			Items: page.items,
		}); err != nil {
			http.Error(w, "failed to encode items", http.StatusInternalServerError)
		}
	}
}

// listPage is one page of the filtered and ordered listing held by the store.
type listPage struct {
	items []model.Item
	total int
	end   int
}

// listPage filters the cache by mime type and query, orders the survivors by
// relevance and cuts the requested window out of them. The caller holds
// cacheMu.
func (s *store) listPage(req model.PaginatedRequest) listPage {
	matched := make([]model.Item, 0, len(s.cache))
	for _, v := range s.cache {
		if req.MIMEType != "" && !strings.Contains(v.MIMEType, req.MIMEType) {
			continue
		}
		if !model.MatchesGlobalSearch(v, req.Search) {
			continue
		}
		matched = append(matched, v)
	}
	ordered := model.OrderItems(matched, req.Search)
	page := listPage{total: len(ordered), end: min(len(ordered), req.Am)}
	if req.Start < page.end {
		page.items = ordered[req.Start:page.end]
	} else {
		page.end = req.Start
	}
	return page
}

// VideoHandlerFunc returns a handler to get a video by ID, if item is not a video
// it will return 404
func (s *store) VideoHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		s.cacheMu.RLock()
		item, ok := s.cache[id]
		s.cacheMu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		pathToMedia := item.Path
		mimeType := item.MIMEType

		if !strings.Contains(mimeType, "video") {
			http.Error(w, "media found, but its not a video", http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", mimeType)
		file, err := os.Open(pathToMedia)
		if err != nil {
			http.Error(w, "media not found", http.StatusNotFound)
			return
		}
		defer file.Close()

		info, err := os.Stat(pathToMedia)
		if err != nil {
			http.Error(w, "media not found", http.StatusNotFound)
			return
		}

		// For MKV files: SmartTV can play the raw container when the audio codec
		// is supported; otherwise serve the cached offline remux. Other clients,
		// and SmartTV seeks (?t=), use the live transcode path.
		if isMKV(item) {
			smartTV := strings.Contains(r.UserAgent(), "SmartTV")
			if smartTV && s.smartTVNeedsRemux(item) {
				s.serveTVRemux(w, r, item)
				return
			}
			if !smartTV || r.URL.Query().Get("t") != "" {
				streamMkvToMp4(w, r, pathToMedia)
				return
			}
		}

		modTime := info.ModTime()
		http.ServeContent(w, r, item.Name, modTime, file)
	}
}

func (s *store) serveTVRemux(w http.ResponseWriter, r *http.Request, item model.Item) {
	remuxPath, err := s.ensureTVRemux(r.Context(), item)
	if err != nil {
		ancli.Errf("prepare SmartTV stream for %v: %v", item.Name, err)
		http.Error(w, "failed to prepare video stream", http.StatusInternalServerError)
		return
	}
	file, err := os.Open(remuxPath)
	if err != nil {
		ancli.Errf("open SmartTV stream for %v: %v", item.Name, err)
		http.Error(w, "video stream not found", http.StatusInternalServerError)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "video stream not found", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", item.MIMEType)
	http.ServeContent(w, r, item.Name, info.ModTime(), file)
}

// smartTVNeedsRemux reports whether the item has an audio stream a SmartTV
// browser cannot decode, such as DTS. The raw MKV then plays without sound.
func (s *store) smartTVNeedsRemux(item model.Item) bool {
	if s.subtitleManager == nil {
		return false
	}
	info, err := s.subtitleManager.Find(item)
	if err != nil {
		ancli.Warnf("smartTV audio probe for %v: %v", item.Name, err)
		return false
	}
	for _, stream := range info.Streams {
		if stream.CodecType != "audio" {
			continue
		}
		switch strings.ToLower(stream.CodecName) {
		case "aac", "mp3", "ac3", "eac3":
		default:
			return true
		}
	}
	return false
}

// StreamHandlerFunc by stripping out the substitle streams using ffmpeg from video media found at
// PathValue id. If there are multiple subtitle streams found, select one at random
func (s *store) StreamListHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("vid")
		if id == "" {
			http.Error(w, "missing vid", http.StatusBadRequest)
			return
		}
		s.cacheMu.Lock()
		item, ok := s.cache[id]
		s.cacheMu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if !strings.Contains(item.MIMEType, "video") {
			http.Error(w, "media found, but its not a video", http.StatusNotFound)
			return
		}

		info, err := s.subtitleManager.Find(item)
		if err != nil {
			ancli.Errf("jsonStore failed to handle StreamList when extracting streams, err: %v", err)
			http.Error(w, "failed to extract streams from media", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(info)
		ancli.Okf("media info served")
	}
}

func (s *store) StreamHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vid := r.PathValue("vid")
		if vid == "" {
			ancli.Errf("missing video ID")
			http.Error(w, "missing video id", http.StatusBadRequest)
			return
		}

		streamIdx := r.PathValue("stream_idx")
		if streamIdx == "" {
			ancli.Errf("missing stream index url param")
			http.Error(w, "missing stream index", http.StatusBadRequest)
			return
		}

		s.cacheMu.RLock()
		cacheFile, exists := s.cache[vid]
		s.cacheMu.RUnlock()
		if !exists {
			ancli.Errf("cache miss for: %v", vid)
			http.Error(w, fmt.Sprintf("cache miss for: '%v'", vid), http.StatusNotFound)
			return
		}

		ancli.Okf("attempting to extract subs for: %v, idx: %v", cacheFile.Name, streamIdx)
		streamData, err := s.subtitleManager.ExtractSubtitles(cacheFile, streamIdx)
		if err != nil {
			ancli.Errf("failed to extract stream: %v", err)
			http.Error(w, "failed to extract stream", http.StatusInternalServerError)
			return
		}
		ancli.Okf("serving file: %v", streamData)
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		http.ServeFile(w, r, streamData)
	}
}

type bitmapCueManager interface {
	CueSheet(item model.Item, streamIndex int) (model.CueSheet, error)
	CueImagePath(item model.Item, streamIndex int, name string) (string, error)
}

// CueSheetHandlerFunc serves the timing manifest for one bitmap subtitle stream.
func (s *store) CueSheetHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		item, streamIndex, ok := s.cueRequest(w, r)
		if !ok {
			return
		}
		manager, ok := s.subtitleManager.(bitmapCueManager)
		if !ok {
			http.Error(w, "bitmap subtitles unavailable", http.StatusNotImplemented)
			return
		}
		sheet, err := manager.CueSheet(item, streamIndex)
		if err != nil {
			ancli.Errf("failed to extract bitmap subtitle cues: %v", err)
			http.Error(w, "failed to extract bitmap subtitle cues", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(sheet); err != nil {
			http.Error(w, "failed to encode bitmap subtitle cues", http.StatusInternalServerError)
		}
	}
}

// CueImageHandlerFunc serves one PNG referenced by a bitmap cue manifest.
func (s *store) CueImageHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		item, streamIndex, ok := s.cueRequest(w, r)
		if !ok {
			return
		}
		manager, ok := s.subtitleManager.(bitmapCueManager)
		if !ok {
			http.Error(w, "bitmap subtitles unavailable", http.StatusNotImplemented)
			return
		}
		imagePath, err := manager.CueImagePath(item, streamIndex, r.PathValue("image"))
		if err != nil {
			http.Error(w, "invalid cue image", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		http.ServeFile(w, r, imagePath)
	}
}

func (s *store) cueRequest(w http.ResponseWriter, r *http.Request) (model.Item, int, bool) {
	vid := r.PathValue("vid")
	if vid == "" {
		http.Error(w, "missing video id", http.StatusBadRequest)
		return model.Item{}, 0, false
	}
	streamIndex, err := strconv.Atoi(r.PathValue("stream_idx"))
	if err != nil {
		http.Error(w, "invalid stream index", http.StatusBadRequest)
		return model.Item{}, 0, false
	}
	s.cacheMu.RLock()
	item, ok := s.cache[vid]
	s.cacheMu.RUnlock()
	if !ok {
		http.NotFound(w, r)
		return model.Item{}, 0, false
	}
	return item, streamIndex, true
}

func (s *store) ImageHandlerFunc() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "" {
			http.Error(w, "missing id", http.StatusBadRequest)
			return
		}
		s.cacheMu.RLock()
		item, ok := s.cache[id]
		s.cacheMu.RUnlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		pathToMedia := item.Path
		mimeType := item.MIMEType

		if !strings.Contains(mimeType, "image") {
			http.Error(w, "media found, but its not an image", http.StatusNotFound)
			return
		}

		w.Header().Set("Content-Type", mimeType)
		file, err := os.Open(pathToMedia)
		if err != nil {
			http.Error(w, "media not found", http.StatusNotFound)
			return
		}
		defer file.Close()

		info, err := os.Stat(pathToMedia)
		if err != nil {
			http.Error(w, "media not found", http.StatusNotFound)
			return
		}

		modTime := info.ModTime()
		http.ServeContent(w, r, item.Name, modTime, file)
	}
}
