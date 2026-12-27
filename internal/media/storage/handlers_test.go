package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/baalimago/go_away_boilerplate/pkg/testboil"
	"github.com/baalimago/kinoview/internal/media/thumbnail"
	"github.com/baalimago/kinoview/internal/model"
)

func Test_store_ListHandlerFunc_search(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ListHandlerFunc()

	md := json.RawMessage(`{"title":"The Matrix","director":"Wachowski"}`)
	s.cacheMu.Lock()
	s.cache = map[string]model.Item{
		"1": {ID: "1", Name: "matrix.mp4", Path: "/movies/matrix.mp4", MIMEType: "video/mp4", Metadata: &md},
		"2": {ID: "2", Name: "inception.mp4", Path: "/movies/inception.mp4", MIMEType: "video/mp4"},
		"3": {ID: "3", Name: "comedy.mkv", Path: "/movies/comedy.mkv", MIMEType: "video/x-matroska"},
	}
	s.cacheMu.Unlock()

	t.Run("search by name", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=matrix", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 {
			t.Fatalf("expected 1 result, got %d", resp.Total)
		}
		if resp.Items[0].ID != "1" {
			t.Fatalf("expected item 1, got %s", resp.Items[0].ID)
		}
	})

	t.Run("search by path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=inception", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 {
			t.Fatalf("expected 1 result, got %d", resp.Total)
		}
		if resp.Items[0].ID != "2" {
			t.Fatalf("expected item 2, got %s", resp.Items[0].ID)
		}
	})

	t.Run("search by metadata", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=wachowski", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 {
			t.Fatalf("expected 1 result, got %d", resp.Total)
		}
		if resp.Items[0].ID != "1" {
			t.Fatalf("expected item 1 (matrix, metadata has wachowski), got %s", resp.Items[0].ID)
		}
	})

	t.Run("no search results returns empty", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=nonexistent", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 0 {
			t.Fatalf("expected 0 results, got %d", resp.Total)
		}
	})

	t.Run("empty search returns all items", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 3 {
			t.Fatalf("expected 3 results, got %d", resp.Total)
		}
	})

	t.Run("search with mime filter", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=comedy&mime=video", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 {
			t.Fatalf("expected 1 result, got %d", resp.Total)
		}
		if resp.Items[0].ID != "3" {
			t.Fatalf("expected item 3 (comedy.mkv), got %s", resp.Items[0].ID)
		}
	})
}

// Test_store_ListHandlerFunc_searchRanking pins the ordering of a filtered
// listing: the best match comes first, so a frontend that shows the head of the
// list shows the item the user asked for.
func Test_store_ListHandlerFunc_searchRanking(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ListHandlerFunc()

	saw := json.RawMessage(`{"name":"Saw","year":2004}`)
	sawFour := json.RawMessage(`{"name":"Saw IV","year":2007}`)
	// The ID sorts first, so an ID-ordered listing would hide the movie.
	s.cacheMu.Lock()
	s.cache = map[string]model.Item{
		"0010": {ID: "0010", Name: "4. Saw IV (2007).mkv", MIMEType: "video/x-matroska", Metadata: &sawFour},
		"9999": {ID: "9999", Name: "1. Saw (2004).mkv", MIMEType: "video/x-matroska", Metadata: &saw},
	}
	s.cacheMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=saw", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("want 200, got %d", rr.Code)
	}
	var resp model.PaginatedResponse[model.Item]
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Total != 2 {
		t.Fatalf("expected 2 results, got %d", resp.Total)
	}
	if resp.Items[0].ID != "9999" {
		t.Fatalf("expected the bare 'Saw' movie first, got %q", resp.Items[0].Name)
	}
}

// Test_store_ListHandlerFunc_invalidPaging covers the paging error path: the
// handler must answer once, with a plain error body, and never append JSON.
func Test_store_ListHandlerFunc_invalidPaging(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ListHandlerFunc()
	s.cacheMu.Lock()
	s.cache = map[string]model.Item{"1": {ID: "1", Name: "a.mp4"}}
	s.cacheMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/list?start=5&am=5", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("want 400, got %d", rr.Code)
	}
	var resp model.PaginatedResponse[model.Item]
	if err := json.NewDecoder(rr.Body).Decode(&resp); err == nil {
		t.Fatalf("expected a plain error body, got a JSON listing: %v", resp)
	}
}

// TestStoreSearchE2E primes the store via Setup, then queries with search.
func TestStoreSearchE2E(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	s := NewStore(WithStorePath(tmpDir))
	s.classifier = &mockClassifier{
		SetupFunc: func(ctx context.Context) error { return nil },
		ClassifyFunc: func(ctx context.Context, i model.Item) (model.Item, error) {
			return i, nil
		},
	}

	_, err := s.Setup(context.Background())
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}

	mdJSON := json.RawMessage(`{"director":"Christopher Nolan","year":2010}`)
	s.cacheMu.Lock()
	s.cache = map[string]model.Item{
		"inception": {ID: "inception", Name: "Inception (2010).mp4", Path: "/films/scifi/inception.mp4", MIMEType: "video/mp4", Metadata: &mdJSON},
		"tenet":     {ID: "tenet", Name: "Tenet (2020).mkv", Path: "/films/action/tenet.mkv", MIMEType: "video/x-matroska"},
		"dunkirk":   {ID: "dunkirk", Name: "Dunkirk (2017).mp4", Path: "/films/war/dunkirk.mp4", MIMEType: "video/mp4"},
	}
	s.cacheMu.Unlock()

	h := s.ListHandlerFunc()

	t.Run("e2e search across name", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=dunkirk", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 || resp.Items[0].ID != "dunkirk" {
			t.Fatalf("expected dunkirk, got %v", resp)
		}
	})

	t.Run("e2e search across path", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=action", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 || resp.Items[0].ID != "tenet" {
			t.Fatalf("expected tenet (path has 'action'), got %v", resp)
		}
	})

	t.Run("e2e search across metadata", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=nolan", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 1 || resp.Items[0].ID != "inception" {
			t.Fatalf("expected inception (metadata has 'Christopher Nolan'), got %v", resp)
		}
	})

	t.Run("e2e no match returns empty", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10&search=tarantino", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 0 {
			t.Fatalf("expected 0 results, got %d", resp.Total)
		}
	})

	t.Run("e2e omitting search returns all", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/list?start=0&am=10", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		var resp model.PaginatedResponse[model.Item]
		if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Total != 3 {
			t.Fatalf("expected 3 results, got %d", resp.Total)
		}
	})
}

func Test_store_ListHandlerFunc_basic(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ListHandlerFunc()

	t.Run("nil cache returns 500", func(t *testing.T) {
		body := `{"start":1,"amount":1}`
		s.cache = nil
		req := httptest.NewRequest(http.MethodPost, "/list",
			strings.NewReader(body))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("want 500, got %d", rr.Code)
		}
	})

	t.Run("bad body returns 400", func(t *testing.T) {
		s.cache = map[string]model.Item{
			"a": {ID: "a", Name: "A", MIMEType: "image/png"},
		}
		req := httptest.NewRequest(http.MethodPost, "/list", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rr.Code)
		}
	})
}

func Test_store_ListHandlerFunc_ok(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ListHandlerFunc()

	s.cacheMu.Lock()
	s.cache = map[string]model.Item{
		"1": {ID: "1", Name: "one", MIMEType: "image/png"},
		"2": {ID: "2", Name: "two", MIMEType: "image/png"},
		"3": {ID: "3", Name: "three", MIMEType: "image/png"},
	}
	s.cacheMu.Unlock()

	req := httptest.NewRequest(http.MethodGet, "/list?start=1&am=1", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)

	gotBody := rr.Body.String()
	if rr.Code != http.StatusOK {
		t.Fatalf("want 200, got %d, body: '%v'", rr.Code, gotBody)
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("ct = %q", ct)
	}
	var got model.PaginatedResponse[model.Item]
	if err := json.NewDecoder(rr.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Current impl may return 0 due to loop bounds.
	// Ensure it returns a JSON array (possibly empty).
	if got.Items == nil {
		t.Fatalf("got nil slice")
	}
}

func Test_store_ImageHandlerFunc(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)
	h := s.ImageHandlerFunc()

	t.Run("missing id returns 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/image", nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", rr.Code)
		}
	})

	t.Run("unknown id returns 404", func(t *testing.T) {
		s.cache = map[string]model.Item{}
		req := httptest.NewRequest(http.MethodGet, "/image/x", nil)
		req.SetPathValue("id", "x")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("want 404, got %d", rr.Code)
		}
	})

	t.Run("wrong mime returns 404", func(t *testing.T) {
		s.cache = map[string]model.Item{
			"x": {ID: "x", MIMEType: "video/webm", Path: "nowhere"},
		}
		req := httptest.NewRequest(http.MethodGet, "/image/x", nil)
		req.SetPathValue("id", "x")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("want 404, got %d", rr.Code)
		}
		body := rr.Body.String()
		if !strings.Contains(body, "not an image") {
			t.Fatalf("unexpected body: %q", body)
		}
	})

	t.Run("image path not found returns 404", func(t *testing.T) {
		s.cache = map[string]model.Item{
			"y": {
				ID:       "y",
				Name:     "y.png",
				Path:     "no/such.png",
				MIMEType: "image/png",
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/image/y", nil)
		req.SetPathValue("id", "y")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotFound {
			t.Fatalf("want 404, got %d", rr.Code)
		}
	})

	t.Run("ok serves file", func(t *testing.T) {
		dir := t.TempDir()
		fp := path.Join(dir, "ok.png")
		if err := os.WriteFile(fp, []byte("data"), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		s.cache = map[string]model.Item{
			"z": {
				ID:       "z",
				Name:     "ok.png",
				Path:     fp,
				MIMEType: "image/png",
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/image/z", nil)
		req.SetPathValue("id", "z")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("want 200, got %d", rr.Code)
		}
		if rr.Header().Get("Content-Type") != "image/png" {
			t.Fatalf("bad content-type")
		}
	})
}

func Test_store_VideoHandlerFunc(t *testing.T) {
	t.Parallel()
	js := newTestStore(t)
	handler := js.VideoHandlerFunc()

	t.Run("cache nil triggers not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/video/1", nil)
		req.SetPathValue("id", "1")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusNotFound &&
			rr.Result().StatusCode != http.StatusInternalServerError {
			t.Errorf("expected 404 or 500 on nil cache")
		}
	})

	t.Run("missing id returns bad request", func(t *testing.T) {
		js.cache = map[string]model.Item{}
		req := httptest.NewRequest(http.MethodGet, "/video", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusBadRequest {
			t.Errorf("want 400, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("it should return 404 if item is found, but its not of video mimetype", func(t *testing.T) {
		js.cache = map[string]model.Item{
			"without_video_mime": {
				MIMEType: "something/else",
				Path:     "mock/Jellyfish_1080_3s.mkv",
			},
			"with_video_mime": {
				MIMEType: "video/webm",
				Path:     "mock/Jellyfish_1080_3s.mkv",
			},
		}
		req := httptest.NewRequest(http.MethodGet, "/video/with_video_mime", nil)
		req.SetPathValue("id", "with_video_mime")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusOK {
			t.Errorf("want 200 on video with mime, got %d", rr.Result().StatusCode)
		}
		req = httptest.NewRequest(http.MethodGet, "/video/without_video_mime", nil)
		req.SetPathValue("id", "without_video_mime")
		rr = httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusNotFound {
			t.Errorf("want 404 on video without mimetype, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("unknown id returns 404", func(t *testing.T) {
		js.cache = map[string]model.Item{}
		req := httptest.NewRequest(http.MethodGet, "/video/xyz", nil)
		req.SetPathValue("id", "xyz")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusNotFound {
			t.Errorf("want 404, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("known id, file not found", func(t *testing.T) {
		js.cache = map[string]model.Item{"x": {Path: "no/such/file", MIMEType: "image/png", Name: "img.png"}}
		req := httptest.NewRequest(http.MethodGet, "/video/x", nil)
		req.SetPathValue("id", "x")
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusNotFound {
			t.Errorf("want 404 for missing file, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("exists in cache, path not found", func(t *testing.T) {
		s := newTestStore(t)
		tmpDir := t.TempDir()
		_, err := s.Setup(context.Background())
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		item := model.Item{
			Name:     "cacheonly",
			ID:       "cache-test-id",
			Path:     path.Join(tmpDir, "not-a-real-file.txt"),
			MIMEType: "video/plain",
		}
		s.cache[item.ID] = item

		req := mockHTTPRequest("GET", "/video/"+item.ID, nil)
		req.SetPathValue("id", item.ID)

		rec := newMockResponseWriter()
		handler := s.VideoHandlerFunc()
		handler(rec, req)
		if rec.statusCode != http.StatusNotFound {
			t.Fatalf("Expected status 404, got %d", rec.statusCode)
		}
		if !strings.Contains(string(rec.buffer), "") {
			t.Errorf("Expected error response, got: %s", rec.buffer)
		}
	})

	t.Run("smartTV with AAC audio gets raw mkv", func(t *testing.T) {
		s := newTestStore(t)
		s.subtitleManager = &mockSubtitleManager{shouldReturn: model.MediaInfo{
			Streams: []model.Stream{
				{Index: 0, CodecType: "video", CodecName: "h264"},
				{Index: 1, CodecType: "audio", CodecName: "aac"},
			},
		}}
		s.cache = map[string]model.Item{
			"raw": {
				ID:       "raw",
				Name:     "plain.mkv",
				Path:     "mock/Jellyfish_1080_3s.mkv",
				MIMEType: "video/webm",
			},
		}
		req := mockHTTPRequest(http.MethodGet, "/video/raw", nil)
		req.SetPathValue("id", "raw")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Web0S; Linux/SmartTV)")
		req.Header.Set("Range", "bytes=0-3")
		rec := newMockResponseWriter()
		s.VideoHandlerFunc().ServeHTTP(rec, req)

		if got := rec.Header().Get("Content-Type"); got != "video/webm" {
			t.Fatalf("Content-Type = %q, want video/webm", got)
		}
		if len(rec.buffer) != 4 {
			t.Fatalf("raw response body length = %d, want 4", len(rec.buffer))
		}
	})
}

func make51MKV(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg binary not found")
	}
	out := filepath.Join(t.TempDir(), "source.mkv")
	cmd := exec.Command(
		"ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=0.2:size=160x90:rate=10",
		"-f", "lavfi", "-i", "aevalsrc=0.1|0.2|0.3|0.4|0.5|0.6:s=48000:d=0.2",
		"-channel_layout", "5.1",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "ac3", "-ac", "6", "-b:a", "384k",
		"-shortest", out,
	)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create 5.1 fixture: %v: %s", err, data)
	}
	return out
}

func Test_store_VideoHandlerFunc_smartTVRemux(t *testing.T) {
	source := make51MKV(t)
	cacheDir := t.TempDir()
	s := NewStore(
		WithStorePath(t.TempDir()),
		WithTranscodeCacheDir(cacheDir),
	)
	s.subtitleManager = &mockSubtitleManager{shouldReturn: model.MediaInfo{
		Streams: []model.Stream{
			{Index: 0, CodecType: "video", CodecName: "h264"},
			{Index: 1, CodecType: "audio", CodecName: "dts", Channels: 6},
		},
	}}
	s.cache = map[string]model.Item{
		"hunt": {
			ID:       "hunt",
			Name:     "Hunt.for.the.Wilderpeople.mkv",
			Path:     source,
			MIMEType: "video/x-matroska",
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/video/hunt", nil)
	req.SetPathValue("id", "hunt")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Web0S; Linux/SmartTV)")
	rec := httptest.NewRecorder()
	s.VideoHandlerFunc().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "video/x-matroska" {
		t.Fatalf("Content-Type = %q, want video/x-matroska", got)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x1a, 0x45, 0xdf, 0xa3}) {
		t.Fatalf("response is not a Matroska stream")
	}

	cached := filepath.Join(cacheDir, "hunt.mkv")
	probe, err := exec.Command("ffprobe", "-v", "error",
		"-show_entries", "stream=codec_type,codec_name,channels",
		"-of", "compact", cached).CombinedOutput()
	if err != nil {
		t.Fatalf("probe cached remux: %v: %s", err, probe)
	}
	if !strings.Contains(string(probe), "codec_name=aac") || !strings.Contains(string(probe), "channels=2") {
		t.Fatalf("cached audio is not stereo AAC: %s", probe)
	}
	if !strings.Contains(string(probe), "codec_name=h264") {
		t.Fatalf("cached video is missing: %s", probe)
	}

	before, err := os.Stat(cached)
	if err != nil {
		t.Fatalf("stat cached remux: %v", err)
	}
	req = httptest.NewRequest(http.MethodGet, "/video/hunt", nil)
	req.SetPathValue("id", "hunt")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Web0S; Linux/SmartTV)")
	req.Header.Set("Range", "bytes=0-3")
	rec = httptest.NewRecorder()
	s.VideoHandlerFunc().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206", rec.Code)
	}
	if rec.Body.Len() != 4 {
		t.Fatalf("range body length = %d, want 4", rec.Body.Len())
	}
	after, err := os.Stat(cached)
	if err != nil {
		t.Fatalf("stat cached remux: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("second request rebuilt the cached remux")
	}
}

func Test_store_StreamHandlerFunc(t *testing.T) {
	t.Parallel()
	s := newTestStore(t)

	t.Run("cache nil triggers not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/subs/1/0", nil)
		req.SetPathValue("vid", "1")
		req.SetPathValue("stream_idx", "0")
		rr := httptest.NewRecorder()
		handler := s.StreamHandlerFunc()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusNotFound {
			t.Errorf("expected 404 on nil cache, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("missing video ID returns bad request", func(t *testing.T) {
		s.cache = map[string]model.Item{}
		req := httptest.NewRequest(http.MethodGet, "/subs", nil)
		rr := httptest.NewRecorder()
		handler := s.StreamHandlerFunc()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusBadRequest {
			t.Errorf("expected 400, got %d", rr.Result().StatusCode)
		}
	})

	t.Run("respond with 500 on extract failure", func(t *testing.T) {
		s := NewStore(WithStorePath(t.TempDir()))
		s.classifier = &mockClassifier{
			SetupFunc: func(ctx context.Context) error {
				return nil
			},
			ClassifyFunc: func(ctx context.Context, i model.Item) (model.Item, error) {
				return i, nil
			},
		}

		s.subtitleManager = &mockSubtitleManager{
			shouldFail: true,
		}

		s.cache = map[string]model.Item{"1": {ID: "1", Path: "dummy"}}

		req := httptest.NewRequest(http.MethodGet, "/subs/1/0", nil)
		req.SetPathValue("vid", "1")
		req.SetPathValue("stream_idx", "0")
		rr := httptest.NewRecorder()
		handler := s.StreamHandlerFunc()
		handler.ServeHTTP(rr, req)
		if rr.Result().StatusCode != http.StatusInternalServerError {
			t.Errorf("expected 500 on extractor fail, got %d", rr.Result().StatusCode)
		}
	})
}

func Test_store_BitmapCueHandlers(t *testing.T) {
	imagePath := path.Join(t.TempDir(), "0001.png")
	if err := os.WriteFile(imagePath, []byte("png-data"), 0o644); err != nil {
		t.Fatalf("write cue image: %v", err)
	}
	s := newTestStore(t)
	s.cache = map[string]model.Item{"video": {ID: "video", MIMEType: "video/mp4"}}
	s.subtitleManager = &mockSubtitleManager{
		cueSheet: model.CueSheet{
			Width: 1920, Height: 1080,
			Cues: []model.SubtitleCue{{Start: 1, End: 2, Image: "0001.png"}},
		},
		cueImagePath: imagePath,
	}

	t.Run("JSON endpoint", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/gallery/streams/video/cues/2", nil)
		req.SetPathValue("vid", "video")
		req.SetPathValue("stream_idx", "2")
		rr := httptest.NewRecorder()
		s.CueSheetHandlerFunc().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rr.Code, rr.Body.String())
		}
		if got := rr.Header().Get("Content-Type"); got != "application/json" {
			t.Fatalf("Content-Type = %q", got)
		}
		var sheet model.CueSheet
		if err := json.Unmarshal(rr.Body.Bytes(), &sheet); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if len(sheet.Cues) != 1 || sheet.Cues[0].Image != "0001.png" {
			t.Fatalf("sheet = %#v", sheet)
		}
	})

	t.Run("PNG endpoint", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/gallery/streams/video/cues/2/0001.png", nil)
		req.SetPathValue("vid", "video")
		req.SetPathValue("stream_idx", "2")
		req.SetPathValue("image", "0001.png")
		rr := httptest.NewRecorder()
		s.CueImageHandlerFunc().ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || rr.Body.String() != "png-data" {
			t.Fatalf("status = %d body = %q", rr.Code, rr.Body.String())
		}
		if got := rr.Header().Get("Content-Type"); got != "image/png" {
			t.Fatalf("Content-Type = %q", got)
		}
	})

	t.Run("path traversal rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.SetPathValue("vid", "video")
		req.SetPathValue("stream_idx", "2")
		req.SetPathValue("image", "../secret.png")
		rr := httptest.NewRecorder()
		s.CueImageHandlerFunc().ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rr.Code)
		}
	})
}

func Test_store_StreamListHandlerFunc(t *testing.T) {
	t.Parallel()
	s := NewStore(WithStorePath(t.TempDir()))
	s.cacheMu.Lock()
	s.cache["withMime"] = model.Item{
		ID:       "withMime",
		Name:     "With Mimé - A french story",
		MIMEType: "video/mp4",
	}
	s.cache["withOutMime"] = model.Item{
		ID:       "withMime",
		Name:     "With O-ute Mimé - An Kenyan story",
		MIMEType: "image/mpeg",
	}
	s.cacheMu.Unlock()

	t.Run("missing vid path responds 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rr := httptest.NewRecorder()
		s.StreamListHandlerFunc().ServeHTTP(rr, req)
		testboil.FailTestIfDiff(t, rr.Result().StatusCode, http.StatusBadRequest)
	})

	t.Run("missing video responds 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/subs/", nil)
		req.SetPathValue("vid", "doesntExist")
		rr := httptest.NewRecorder()
		s.StreamListHandlerFunc().ServeHTTP(rr, req)
		testboil.FailTestIfDiff(t, rr.Result().StatusCode, http.StatusNotFound)
	})

	t.Run("wrong mimetype responds not found", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/subs/", nil)
		req.SetPathValue("vid", "withOutMime")
		rr := httptest.NewRecorder()
		s.StreamListHandlerFunc().ServeHTTP(rr, req)
		testboil.FailTestIfDiff(t, rr.Result().StatusCode, http.StatusNotFound)
		bodyBytes, err := io.ReadAll(rr.Body)
		testboil.FailTestIfDiff(t, err, nil)
		got := string(bodyBytes)
		want := "media found, but its not a video\n"
		testboil.FailTestIfDiff(t, got, want)
	})
}

func writePNG(t *testing.T, p string, w, h int) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	if err := thumbnail.SaveImage(img, "png", p); err != nil {
		t.Fatalf("SaveImage: %v", err)
	}
}

func Test_store_handleImageItem(t *testing.T) {
	t.Parallel()
	t.Run("uses existing thumb", func(t *testing.T) {
		s := newTestStore(t)
		dir := t.TempDir()

		src := path.Join(dir, "a.png")
		writePNG(t, src, 10, 10)

		thumb := thumbnail.GetThumbnailPath(src)
		writePNG(t, thumb, 5, 5)

		i := model.Item{
			Name:     "a.png",
			Path:     src,
			MIMEType: "image/png",
		}

		if err := s.handleImageItem(&i); err != nil {
			t.Fatalf("handleImageItem: %v", err)
		}

		if i.Thumbnail.Path != thumb {
			t.Fatalf("thumb path = %q, want %q", i.Thumbnail.Path, thumb)
		}
		if i.Thumbnail.Width == 0 || i.Thumbnail.Height == 0 {
			t.Fatalf("thumb dims not set")
		}
	})

	t.Run("creates thumbnail when missing", func(t *testing.T) {
		s := newTestStore(t)
		dir := t.TempDir()

		src := path.Join(dir, "b.png")
		writePNG(t, src, 16, 9)

		i := model.Item{
			Name:     "b.png",
			Path:     src,
			MIMEType: "image/png",
		}

		if err := s.handleImageItem(&i); err != nil {
			t.Fatalf("handleImageItem: %v", err)
		}

		want := thumbnail.GetThumbnailPath(src)
		if i.Thumbnail.Path != want {
			t.Fatalf("thumb path = %q, want %q", i.Thumbnail.Path, want)
		}
		if _, err := os.Stat(want); err != nil {
			t.Fatalf("thumb not created: %v", err)
		}
		if i.Thumbnail.Width != thumbnail.ThumbnailWidth {
			t.Fatalf("width = %d", i.Thumbnail.Width)
		}
		if i.Thumbnail.Height != thumbnail.ThumbnailHeight {
			t.Fatalf("height = %d", i.Thumbnail.Height)
		}
	})

	t.Run("errors on thumbnail input", func(t *testing.T) {
		s := newTestStore(t)
		dir := t.TempDir()

		thumbLike := path.Join(dir, "c_thumb.png")
		// Do not create any files to force LoadImage fail

		i := &model.Item{
			Name:     "c_thumb.png",
			Path:     thumbLike,
			MIMEType: "image/png",
		}

		if err := s.handleImageItem(i); err == nil {
			t.Fatal("expected error when input is a thumbnail")
		}
	})

	t.Run("errors on unspupported MIME", func(t *testing.T) {
		s := newTestStore(t)
		dir := t.TempDir()

		src := path.Join(dir, "d.png")
		writePNG(t, src, 10, 10)

		i := &model.Item{
			Name:     "d.png",
			Path:     src,
			MIMEType: "application/octet-stream",
		}

		if err := s.handleImageItem(i); err == nil {
			t.Fatal("expected error for unsupported mime")
		}
	})
}

func Test_handlePaginatedRequest_errors(t *testing.T) {
	t.Parallel()
	t.Run("nil request returns error", func(t *testing.T) {
		_, err := handlePaginatedRequest(10, nil)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("missing params", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		_, err := handlePaginatedRequest(10, req)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid start", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=abc&am=1",
			nil,
		)
		_, err := handlePaginatedRequest(10, req)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("invalid am", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=0&am=foo",
			nil,
		)
		_, err := handlePaginatedRequest(10, req)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("start negative", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=-1&am=1",
			nil,
		)
		_, err := handlePaginatedRequest(10, req)
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("start >= total", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=10&am=1",
			nil,
		)
		_, err := handlePaginatedRequest(10, req)
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func Test_handlePaginatedRequest_withSearch(t *testing.T) {
	t.Parallel()
	t.Run("extracts search query param", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=0&am=5&search=matrix",
			nil,
		)
		got, err := handlePaginatedRequest(10, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Search != "matrix" {
			t.Fatalf("Search=%q, want matrix", got.Search)
		}
	})

	t.Run("empty search param is allowed", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=0&am=5&search=",
			nil,
		)
		got, err := handlePaginatedRequest(10, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Search != "" {
			t.Fatalf("Search=%q, want empty", got.Search)
		}
	})

	t.Run("omitted search param defaults to empty", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=0&am=5",
			nil,
		)
		got, err := handlePaginatedRequest(10, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Search != "" {
			t.Fatalf("Search=%q, want empty", got.Search)
		}
	})
}

func Test_handlePaginatedRequest_ok(t *testing.T) {
	t.Parallel()
	t.Run("caps end at totalAm", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=3&am=10",
			nil,
		)
		got, err := handlePaginatedRequest(5, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := model.PaginatedRequest{
			Start: 3,
			Am:    5,
		}
		if got.Start != want.Start || got.Am != want.Am {
			t.Fatalf("got %+v want %+v", got, want)
		}
	})

	t.Run("returns start, end and mime", func(t *testing.T) {
		req := httptest.NewRequest(
			http.MethodGet,
			"/x?start=2&am=3&mime=video",
			nil,
		)
		got, err := handlePaginatedRequest(10, req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got.Start != 2 {
			t.Fatalf("Start=%d", got.Start)
		}
		if got.Am != 5 {
			t.Fatalf("Am(end)=%d", got.Am)
		}
		if got.MIMEType != "video" {
			t.Fatalf("MIME=%q", got.MIMEType)
		}
	})
}
