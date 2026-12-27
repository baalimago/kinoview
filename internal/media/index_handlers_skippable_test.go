package media

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// countingStore is the store double of the skippable read tests: Snapshot
// answers the stored items and counts its calls, every other Storage method
// records a call, so a read that reaches past the snapshot is visible.
type countingStore struct {
	items      []model.Item
	snapshots  atomic.Int64
	otherCalls atomic.Int64
}

func (c *countingStore) Setup(context.Context) (<-chan error, error) {
	c.otherCalls.Add(1)
	return nil, nil
}

func (c *countingStore) Start(context.Context) { c.otherCalls.Add(1) }

func (c *countingStore) Store(context.Context, model.Item) error {
	c.otherCalls.Add(1)
	return nil
}

func (c *countingStore) Snapshot() []model.Item {
	c.snapshots.Add(1)
	return c.items
}

// otherHandler is the shared body of the Storage handler-func methods: a read
// has no business asking the store for a handler.
func (c *countingStore) otherHandler() http.HandlerFunc {
	c.otherCalls.Add(1)
	return func(http.ResponseWriter, *http.Request) {}
}

func (c *countingStore) ListHandlerFunc() http.HandlerFunc       { return c.otherHandler() }
func (c *countingStore) VideoHandlerFunc() http.HandlerFunc      { return c.otherHandler() }
func (c *countingStore) ImageHandlerFunc() http.HandlerFunc      { return c.otherHandler() }
func (c *countingStore) StreamListHandlerFunc() http.HandlerFunc { return c.otherHandler() }
func (c *countingStore) StreamHandlerFunc() http.HandlerFunc     { return c.otherHandler() }

// countingFingerprinter, countingScanner and countingRenderer are the series
// scan seams wired to the indexer: none of them may be called by a read.
type countingFingerprinter struct{ calls atomic.Int64 }

func (c *countingFingerprinter) Ensure(context.Context, series.Episode) (series.Fingerprint, error) {
	c.calls.Add(1)
	return series.Fingerprint{}, nil
}

type countingScanner struct{ calls atomic.Int64 }

func (c *countingScanner) Scan([]series.Fingerprint) []series.Candidate {
	c.calls.Add(1)
	return nil
}

type countingRenderer struct{ calls atomic.Int64 }

func (c *countingRenderer) Render(context.Context, []series.FrameRequest) ([]series.Still, error) {
	c.calls.Add(1)
	return nil, nil
}

// skippableBytes marshals the expected body of one item, without the trailing
// newline an encoder would add.
func skippableBytes(t *testing.T, segments ...model.SkippableSegment) string {
	t.Helper()
	if segments == nil {
		segments = []model.SkippableSegment{}
	}
	body, err := json.Marshal(skippableResponse{Segments: segments})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(body)
}

// newSkippableIndexer builds an indexer over the counting store holding items,
// with no agent, skipper or scan seam configured.
func newSkippableIndexer(t *testing.T, items ...model.Item) (*Indexer, *countingStore) {
	t.Helper()
	store := &countingStore{items: items}
	indexer := newIndexer(t, WithStorage(store))
	return indexer, store
}

// getSkippable sends one request straight at the handler, as a route match
// would have already filled the path value.
func getSkippable(h http.Handler, method, id string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/skippable/"+id, nil)
	req.SetPathValue("id", id)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// TestSkippableHandler_Sorted proves acceptance row 1, clause
// route.getskippable.1: the stored segments come back in startSec order with
// the kinds they were stored with.
func TestSkippableHandler_Sorted(t *testing.T) {
	t.Parallel()
	item := model.Item{ID: "ep-1", Skippable: []model.SkippableSegment{
		{StartSec: 20, EndSec: 30, Kind: model.SkippablePreview},
		{StartSec: 10, EndSec: 20, Kind: model.SkippableIntro},
	}}
	indexer, _ := newSkippableIndexer(t, item)

	t.Run("route.getskippable.1 sorted by startSec ascending", func(t *testing.T) {
		rec := getSkippable(indexer.skippableHandler(), http.MethodGet, "ep-1")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		want := skippableBytes(t,
			model.SkippableSegment{StartSec: 10, EndSec: 20, Kind: model.SkippableIntro},
			model.SkippableSegment{StartSec: 20, EndSec: 30, Kind: model.SkippablePreview},
		)
		if got := rec.Body.String(); got != want {
			t.Fatalf("body = %s, want %s", got, want)
		}
	})

	t.Run("route.getskippable.1 the snapshot is not reordered in place", func(t *testing.T) {
		_ = getSkippable(indexer.skippableHandler(), http.MethodGet, "ep-1")
		if got := item.Skippable[0].StartSec; got != 20 {
			t.Fatalf("stored slice reordered: first startSec = %v, want 20", got)
		}
	})
}

// TestSkippableHandler_Empty proves acceptance row 2 and the empty-set row of
// the error management table: an item carrying no segments answers
// {"segments":[]} byte for byte, never null.
func TestSkippableHandler_Empty(t *testing.T) {
	t.Parallel()
	indexer, _ := newSkippableIndexer(t, model.Item{ID: "ep-2"})

	t.Run("route.getskippable.1 an item with no segments answers an empty array", func(t *testing.T) {
		rec := getSkippable(indexer.skippableHandler(), http.MethodGet, "ep-2")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got, want := rec.Body.String(), `{"segments":[]}`; got != want {
			t.Fatalf("body = %q, want %q", got, want)
		}
	})
}

// TestSkippableHandler_NotFound proves acceptance row 3 and the unknown-id row
// of the error management table: an unknown id answers 404 with no body.
func TestSkippableHandler_NotFound(t *testing.T) {
	t.Parallel()
	indexer, _ := newSkippableIndexer(t, model.Item{ID: "ep-3"})

	t.Run("route.getskippable.2 unknown id answers 404 with no body", func(t *testing.T) {
		rec := getSkippable(indexer.skippableHandler(), http.MethodGet, "nope")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (body %q)", rec.Code, rec.Body.String())
		}
		if got := rec.Body.String(); got != "" {
			t.Fatalf("body = %q, want empty", got)
		}
	})
}

// TestSkippableHandler_MethodNotAllowed proves acceptance row 4 and the
// non-GET row of the error management table: every method other than GET
// answers 405, at the handler and through the mounted mux.
func TestSkippableHandler_MethodNotAllowed(t *testing.T) {
	t.Parallel()
	indexer, _ := newSkippableIndexer(t, model.Item{ID: "ep-4"})
	mounted := indexer.Handler()

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		t.Run("route.getskippable.3 "+method+" on the handler", func(t *testing.T) {
			rec := getSkippable(indexer.skippableHandler(), method, "ep-4")
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405", rec.Code)
			}
		})

		t.Run("route.getskippable.3 "+method+" on the mounted mux answers 405", func(t *testing.T) {
			req := httptest.NewRequest(method, "/skippable/ep-4", nil)
			rec := httptest.NewRecorder()
			mounted.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405 (body %q)", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Allow"); got != http.MethodGet {
				t.Fatalf("Allow = %q, want %q", got, http.MethodGet)
			}
			if got := rec.Body.String(); got != "" {
				t.Fatalf("body = %q, want empty", got)
			}
		})
	}
}

// TestSkippableHandler_StoredOnly proves acceptance row 5, clause
// route.getskippable.4: the body comes from the store snapshot and nothing is
// computed at read time.
func TestSkippableHandler_StoredOnly(t *testing.T) {
	t.Parallel()
	item := model.Item{ID: "ep-5", Skippable: []model.SkippableSegment{
		{StartSec: 12, EndSec: 74, Kind: model.SkippableIntro},
	}}
	indexer, store := newSkippableIndexer(t, item)
	fp, sc, fr := &countingFingerprinter{}, &countingScanner{}, &countingRenderer{}
	indexer.seriesFingerprinter = fp
	indexer.seriesScanner = sc
	indexer.seriesRenderer = fr

	t.Run("route.getskippable.4 no scan, fingerprint, frame or model runs on a read", func(t *testing.T) {
		rec := getSkippable(indexer.skippableHandler(), http.MethodGet, "ep-5")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got, want := rec.Body.String(), skippableBytes(t, item.Skippable...); got != want {
			t.Fatalf("body = %s, want %s", got, want)
		}
		if got := store.snapshots.Load(); got != 1 {
			t.Fatalf("Snapshot calls = %d, want 1", got)
		}
		if got := store.otherCalls.Load(); got != 0 {
			t.Fatalf("other store calls = %d, want 0", got)
		}
		if got := fp.calls.Load(); got != 0 {
			t.Fatalf("fingerprinter calls = %d, want 0", got)
		}
		if got := sc.calls.Load(); got != 0 {
			t.Fatalf("scanner calls = %d, want 0", got)
		}
		if got := fr.calls.Load(); got != 0 {
			t.Fatalf("renderer calls = %d, want 0", got)
		}
	})
}

// TestSkippableHandler_MountedWithoutSkipper proves acceptance row 6, clause
// route.getskippable.5: an indexer with no skipper configured still answers.
func TestSkippableHandler_MountedWithoutSkipper(t *testing.T) {
	t.Parallel()
	item := model.Item{ID: "ep-6", Skippable: []model.SkippableSegment{
		{StartSec: 3, EndSec: 9, Kind: model.SkippableRecap},
	}}
	indexer, _ := newSkippableIndexer(t, item)
	if indexer.recommender != nil || indexer.butler != nil || indexer.concierge != nil ||
		indexer.troupe != nil || indexer.seriesFingerprinter != nil ||
		indexer.seriesScanner != nil || indexer.seriesRenderer != nil {
		t.Fatal("expected an indexer with no skipper or agent configured")
	}

	t.Run("route.getskippable.5 the route answers 200 with no skipper", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/skippable/ep-6", nil)
		rec := httptest.NewRecorder()
		indexer.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got, want := rec.Body.String(), skippableBytes(t, item.Skippable...); got != want {
			t.Fatalf("body = %s, want %s", got, want)
		}
	})
}

// TestSkippableHandler_PublicPath proves acceptance row 7, clause
// route.getskippable.5: the serve mux mounted with /gallery/ stripped reaches
// the handler at GET /gallery/skippable/{id}, and the route lives inside that
// gallery mux and nowhere else.
func TestSkippableHandler_PublicPath(t *testing.T) {
	t.Parallel()
	item := model.Item{ID: "ep-7", Skippable: []model.SkippableSegment{
		{StartSec: 12, EndSec: 74, Kind: model.SkippableIntro},
	}}
	indexer, _ := newSkippableIndexer(t, item)
	mux := http.NewServeMux()
	mux.Handle("/gallery/", http.StripPrefix("/gallery", indexer.Handler()))

	t.Run("route.getskippable.5 the public path returns the same body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/gallery/skippable/ep-7", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
		}
		if got, want := rec.Body.String(), skippableBytes(t, item.Skippable...); got != want {
			t.Fatalf("body = %s, want %s", got, want)
		}
	})

	t.Run("route.getskippable.5 the route is registered inside the gallery mux only", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/skippable/ep-7", nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 outside the gallery mount", rec.Code)
		}
	})

	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		t.Run("route.getskippable.3 "+method+" on the public path answers 405", func(t *testing.T) {
			req := httptest.NewRequest(method, "/gallery/skippable/ep-7", nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("status = %d, want 405 (body %q)", rec.Code, rec.Body.String())
			}
			if got := rec.Body.String(); got != "" {
				t.Fatalf("body = %q, want empty", got)
			}
		})
	}
}
