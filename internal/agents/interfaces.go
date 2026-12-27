package agents

import (
	"context"
	"io"

	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

type Classifier interface {
	Setup(context.Context) error

	// Classify some item in a blocking manner. Expected to take up to 10-30 seconds
	// since implementation may be LLM based
	Classify(context.Context, model.Item) (model.Item, error)

	// Clone returns an independent copy of this classifier. The clone shares no
	// mutable state with the original — each clone has its own LLM agent and
	// output writer. This allows multiple workers to classify concurrently
	// without data races on shared classifier state.
	Clone() Classifier
}

// Recommender recommends some piece of media given some semantic
// request from the user, along with context. It's the predecessor of
// the Butler.
type Recommender interface {
	Setup(context.Context) error

	// Recommend some item from a slice of items based on some request
	// Expected to be slow and blocking, as recommendation is most likely done
	// by some agentic LLM
	Recommend(context.Context, string, []model.Item) (model.Item, error)
}

// Butler will attempt to figure out the needs of the user before
// the user does, and serve it on the viewers next return. Whenever
// the user has ended their session, the butler will start figuring out
// what recommendations to give on the next return based on viewing
// patterns and available content.
type Butler interface {
	// Setup the butler
	Setup(context.Context) error

	// PrepSuggestions by analyzing the client context and library
	PrepSuggestions(context.Context, model.ClientContext, []model.Item) ([]model.Suggestion, error)
}

// Concierge is a better butler. Butler was an advanced workflow with
// many tools at its disposal, but ultimately it had a singulra purpose.
// Concierge will act autonomously and be run at a fixed interval using a set
// of tools designed to act on the Kinoview media state
type Concierge interface {
	// Setup the Concierge, validate config etc. Return a chan err for runtime errors.
	Setup(context.Context) error

	// Run the Concierge, blocking operation. Returns the last message from the concierge
	// On Run error -> returns error
	// On context cancel -> Gracefully shuts down operations, closes chan error on defer
	Run(ctx context.Context) (string, error)
}

// Skipper inspects the nominated candidates of the scan unit it is bound to and
// writes one annotation set. (R6, R7)
type Skipper interface {
	// AnalyzeSeries runs one skipper run for the bound scan unit.
	//  (skipper.analyzeseries.1) It returns nil only after
	//  series_write_skippable accepted one complete annotation set; a run that
	//  ends without an accepted write returns an error. (E2, E4, R3)
	//  (skipper.analyzeseries.2) Exactly one model run happens per call, over the
	//  three series tools and no other tool; that run is the only model or
	//  network call in any skippable path. (R2, R7)
	//  (skipper.analyzeseries.3) A model, tool or context failure returns an error
	//  and leaves every annotation untouched. (E4, R3)
	//  (skipper.analyzeseries.4) Every tool the run can call is bound to the same
	//  scan unit. (E1)
	//  (skipper.analyzeseries.5) The prompt states that a candidate proves signal
	//  repetition and not skippability, that frames must be looked at before a
	//  kind is written, and that a write replaces the whole scan-unit set.
	//  (R6, E2)
	AnalyzeSeries(ctx context.Context) error
}

// SkipperFactory binds a skipper to one scan unit. (E1)
type SkipperFactory interface {
	// Bind returns a skipper whose tools operate on unit alone.
	//  (skipperfactory.bind.1) A unit with fewer than two episodes is an error.
	//  (E1, E6)
	//  (skipperfactory.bind.2) Two binds for different units return independent
	//  skippers: no tool of one reaches the other's unit. (E1)
	Bind(unit series.ScanUnit) (Skipper, error)
}

type ItemGetter interface {
	GetItemByID(ID string) (model.Item, error)
	GetItemByName(Name string) (model.Item, error)
}

// ItemLister provides a read-only snapshot of items in the media library.
// Useful for building search/browse tools without tying them to a specific store implementation.
type ItemLister interface {
	Snapshot() []model.Item
}

type MetadataManager interface {
	UpdateMetadata(model.Item, string) error
}

// SkippableWriter replaces the skippable segments of the episodes of one scan
// unit. (R3, R4, K3)
type SkippableWriter interface {
	// SetSkippable replaces the stored segments of every item in ids.
	//  (skippablewriter.setskippable.1) entries holds, per item ID, the
	//  complete segment list of that episode; an ID of ids that is missing from
	//  entries is cleared. An entry whose ID is not in ids is refused. (R3, E2)
	//  (skippablewriter.setskippable.2) Every entry is validated before any
	//  change: each segment has a finite StartSec and EndSec with
	//  0 <= StartSec < EndSec and one of the six kinds; each episode's list is
	//  sorted by StartSec and non-overlapping, adjacent segments allowed. (K1,
	//  K5)
	//  (skippablewriter.setskippable.3) A refused or failed write leaves the
	//  in-memory cache and every store file unchanged. (R3, K3)
	//  (skippablewriter.setskippable.4) A valid write replaces the whole
	//  scan-unit set in one call: the episodes in entries carry their new
	//  segments and the remaining ids carry none. (E2, R3)
	//  (skippablewriter.setskippable.5) SetSkippable is the only path that
	//  changes stored segments: storing or re-scanning an item, with or without
	//  an ID, preserves its segments, and segments survive a restart because
	//  they are persisted with the item. (R4, K3)
	//  (skippablewriter.setskippable.6) An unknown item ID is refused.
	//  (K3)
	SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error
}

// SuggestionManager manages suggestions. Stores them for whoever wants some suggestions
type SuggestionManager interface {
	// List the currently stored suggestions
	List() ([]model.Suggestion, error)
	// Remove some suggestion from the store
	Remove(ID string) error
	// Add suggestion to the store
	Add(model.Suggestion) error
}

// StreamManager which handles subtitle extraction and analysis
type StreamManager interface {
	// Find subtitle information about some item
	Find(item model.Item) (model.MediaInfo, error)

	// ExtractSubtitles the subtitles, return string to path to the file where the subtitles are extracted. On subsequent
	// calls, the subtitles will be checked from fle. As such, it's possible to preload subs
	ExtractSubtitles(item model.Item, streamIndex string) (string, error)
}

type SubtitleSelector interface {
	// Select returns the index of the best english subtitle stream, or error if none found
	Select(ctx context.Context, streams []model.Stream) (int, error)
}

// ClientContextManager manages the user context and allows
type ClientContextManager interface {
	// AllClientContexts returns a snapshot of all client contexts for every session
	AllClientContexts() []model.ClientContext

	// StoreClientContext and persist on disk. Will error on failure to store.
	StoreClientContext(model.ClientContext) error
}

// OutputSetter sets the output of some module. Intent is for modules to write
// their output to files instead of causing racy logs in stdout
type OutputSetter interface {
	// SetOutput to some Writer
	SetOutput(io.Writer) error
}
