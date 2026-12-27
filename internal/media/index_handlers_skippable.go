package media

import (
	"encoding/json"
	"net/http"
	"sort"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/model"
)

// skippableResponse is the body of the skippable read route. Segments is never
// nil, so an item carrying no annotations answers {"segments":[]} and never
// null. (route.getskippable.1)
type skippableResponse struct {
	Segments []model.SkippableSegment `json:"segments"`
}

// skippableHandler serves the stored skippable segments of one item. It is
// mounted as "GET /skippable/{id}" on the indexer mux, which the serve wiring
// exposes under /gallery/, so the public route is GET /gallery/skippable/{id}.
// The method-less "/skippable/{id}" pattern sits beside it, so a non-GET
// request reaches this handler and answers its 405 instead of falling through
// to the "/" catch-all store listing.
//
//	(route.getskippable.1) A 200 body is {"segments":[…]} where segments is
//	always a JSON array ([] when the item carries none) of the item's stored
//	segments sorted by startSec ascending, each with startSec, endSec and the
//	kind it was stored with. (K2)
//	(route.getskippable.2) An id that is not in the store answers 404 with no
//	body. (K2)
//	(route.getskippable.3) Any method other than GET answers 405. (K2)
//	(route.getskippable.4) The body is the item's stored segments read from the
//	store snapshot: no scan, no fingerprint, no frame and no model runs on this
//	path, and nothing is derived at read time. (R4, R2)
//	(route.getskippable.5) The route is registered on the indexer mux
//	unconditionally, so it answers whether or not a skipper is configured. (K2)
func (i *Indexer) skippableHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		item, found := itemByID(i.store.Snapshot(), r.PathValue("id"))
		if !found {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, err := json.Marshal(skippableResponse{Segments: sortedSkippable(item.Skippable)})
		if err != nil {
			ancli.Errf("skippable: encode item %q: %v", item.ID, err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write(body); err != nil {
			ancli.Errf("skippable: write item %q: %v", item.ID, err)
		}
	}
}

// itemByID returns the item with the given id from a store snapshot.
func itemByID(items []model.Item, id string) (model.Item, bool) {
	for _, item := range items {
		if item.ID == id {
			return item, true
		}
	}
	return model.Item{}, false
}

// sortedSkippable returns a copy of the stored segments ordered by startSec
// ascending. The snapshot's own slice is never reordered in place.
// (route.getskippable.1)
func sortedSkippable(stored []model.SkippableSegment) []model.SkippableSegment {
	segments := make([]model.SkippableSegment, len(stored))
	copy(segments, stored)
	sort.SliceStable(segments, func(a, b int) bool {
		return segments[a].StartSec < segments[b].StartSec
	})
	return segments
}
