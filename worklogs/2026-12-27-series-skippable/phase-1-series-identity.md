# Phase 1 — Series identity

**Parent:** series · **Class:** contract · [README](README.md)

## Goal

One series definition: a scan unit per season of a show, the parameter set every series path keys on, and the digest that identifies a scan unit's annotation inputs.

## Interface

Written to `internal/model/item.go` (repository model addition).

```go
package model

import (
	"encoding/json"
	"time"
)

type Item struct {
	ID        string
	Path      string
	Thumbnail Image
	Name      string
	MIMEType  string
	Metadata  *json.RawMessage

	ClassificationAttempts int       `json:"classificationAttempts,omitempty"`
	ClassificationLastTry  time.Time `json:"classificationLastTry"`
	ClassificationError    string    `json:"classificationError,omitempty"`

	SubtitlePaths []string `json:"subtitlePaths,omitempty"`

	// Size is the underlying file's size in bytes, supplied by repository ingest;
	// series grouping consumes it as-is and does not stat the path. (S8)
	//  (item.size.1)
	Size int64
	// ModTime is the underlying file's modification time, supplied by repository
	// ingest; series grouping consumes it as-is and does not stat the path. (S8)
	//  (item.modtime.1)
	ModTime time.Time
}
```

Written to `internal/media/watcher/watcher_recursive.go` (repository ingest).

```go
// checkFile emits supported media discovered at p.
//  (watcher.checkfile.1) Every emitted item carries Size and ModTime from the
//  successful os.Stat result for p. (S8)
func (rw *recursiveWatcher) checkFile(p string) error
```

Written to `internal/media/storage/store.go` (repository ingest).

```go
// loadPersistedItems loads persisted items whose underlying paths still exist.
//  (store.loadpersisteditems.1) Every loaded item carries Size and ModTime from
//  the os.Stat result for its underlying path, replacing persisted values. (S8)
func (s *store) loadPersistedItems(storeDirPath string) error

// Store adds or updates an item.
//  (store.store.1) When the incoming item has an empty ID and resolves to an
//  existing stored item, the update keeps the stored ID and metadata while
//  taking the incoming Size and ModTime. (S8)
func (s *store) Store(ctx context.Context, i model.Item) error
```

Written to `internal/series/identity.go` (new package `series`).

```go
package series

import (
	"time"

	"github.com/baalimago/kinoview/internal/model"
)

// Window selects the spans of a media file a scan decodes: the first HeadSec
// seconds and the last TailSec seconds. Both zero decodes the whole file.
type Window struct {
	HeadSec float64 `json:"headSec"`
	TailSec float64 `json:"tailSec"`
}

// Episode is one episode of a scan unit: the identity the fingerprint cache
// and the digest key on.
type Episode struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Season  int       `json:"season"`
	Episode int       `json:"episode"`
}

// ScanUnit is one season of one series: the unit the scanner, the skipper, the
// digest and every skippable write operate on. (R8)
type ScanUnit struct {
	ShowKey  string    `json:"showKey"` // normalized show name: trimmed, lower-cased
	ShowName string    `json:"showName"`
	Season   int       `json:"season"`
	Episodes []Episode `json:"episodes"`
}

// Params is the README series parameter table as a value: every number that
// can change a fingerprint, a scan or a digest. (S7)
type Params struct {
	FingerprintVersion   int     `json:"fingerprintVersion"`
	Window               Window  `json:"window"`
	FrameWindowSec       float64 `json:"frameWindowSec"`  // audio window per frame
	HopSec               float64 `json:"hopSec"`          // distance between frames
	Bands                int     `json:"bands"`           // log-spaced 40-4000 Hz
	MinRMS               float64 `json:"minRms"`
	SampleRate           int     `json:"sampleRate"`
	NiceLevel            int     `json:"niceLevel"`
	ProbeMargin          float64 `json:"probeMargin"`
	MaxKeyOccurrences    int     `json:"maxKeyOccurrences"`
	MinVotes             int     `json:"minVotes"`
	MaxPeaks             int     `json:"maxPeaks"`
	PeakRadiusFrames     int     `json:"peakRadiusFrames"`
	MinCosine            float64 `json:"minCosine"`
	AlignToleranceFrames int     `json:"alignToleranceFrames"`
	MaxGapFrames         int     `json:"maxGapFrames"`
	SameEpisodeOverlap   float64 `json:"sameEpisodeOverlap"`
	MinDurationSec       float64 `json:"minDurationSec"`
	MinSupport           int     `json:"minSupport"`
	MaxCandidates        int     `json:"maxCandidates"`
	FrameWidth           int     `json:"frameWidth"`
	MaxFramesPerRender   int     `json:"maxFramesPerRender"`
}

// Group is the only series definition: the shows browser and the skipper read
// it. (R1)
type Group interface {
	// Series returns the library browser grouping: the shows, seasons and
	// episodes the shows page serves, in the pages order.
	//  (group.series.1) Non-video items and items the classifier marked as an
	//  extra belong to no show; everything else that parses as an episode does.
	//  (group.series.2) Shows are ordered by lower-cased name, seasons by
	//  number, episodes by number with ties in snapshot order. (S1)
	Series(items []model.Item) []model.ShowSeries

	// ScanUnits returns one unit per (show, season) that holds at least one
	// episode.
	//  (group.scanunits.1) Units are ordered by ShowKey then Season; the
	//  episodes of a unit by episode number then ID. (R1, R8)
	//  (group.scanunits.2) Each episode carries the snapshot item's ID, name,
	//  path, file size and mtime; the unit carries the trimmed show name and
	//  its lower-cased key. (R8)
	//  (group.scanunits.3) Every item Series places in a show season appears in
	//  exactly one unit, and no movie, extra or non-video item appears in any
	//  unit. (R1, S1)
	ScanUnits(items []model.Item) []ScanUnit
}

// DefaultParams returns the README series parameter defaults.
//  (defaultparams.1) Version 1; a 0.5 s audio window every 0.25 s; 16
//  log-spaced bands over 40-4000 Hz; min RMS 0.002; 8000 Hz at nice 19; head
//  window 480 s and tail window 240 s; probe margin 0.08; at most 16 key
//  occurrences; at least 3 votes; at most 8 peaks; an 8-frame peak radius;
//  min cosine 0.90; +-1 frame alignment; a 1-frame max gap; a 0.5 same-episode
//  overlap; 3.0 s min duration; support 2; 20 candidates; 480 px frames; 6
//  frames per render. (S7)
func DefaultParams() Params

// ScanMode reports the scan mode the window selects: "full" when HeadSec and
// TailSec are both zero, "headtail" otherwise, and no other value. (S7)
//  (params.scanmode.1)
func (p Params) ScanMode() string

// Digest returns the canonical hash of the scan unit's annotation inputs: the
// unit key, season and episodes (sorted by ID, with size and mtime), the scan
// mode, the canonical form of every parameter in p, and skipperVersion.
//  (digest.1) Equal inputs return equal digests; any change in an episode ID,
//  size or mtime, in the show key or season, in any parameter value or in
//  skipperVersion returns a different digest. (S7)
//  (digest.2) The digest does not depend on the order of unit.Episodes.
//  (S7, R2)
func Digest(unit ScanUnit, p Params, skipperVersion int) string

// NewGroup returns the Group implementation. (R1)
//  (newgroup.1)
func NewGroup() Group
```

Consumes: `model.Item` (repository, including the `Size` and `ModTime` fields specified above), `model.ShowSeries` (repository); `media.buildSeries` (repository — the grouping this interface replaces; the shows handler re-points to `series.Group`).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                | Proof                                                |
| --- | -------------------------------------------------------------------------------- | --------------------- | ---------------------------------------------------- |
| 1   | The shows page serves the pre-existing grouping through `series.Group`           | group.series.1, S1    | `go test ./internal/media -run TestShows` (unedited) |
| 2   | Every shows-page episode appears in exactly one scan unit and no other item does | group.scanunits.3     | `TestGroupContract_ScanUnitsPartition`               |
| 3   | A show's scan units are one per season, ordered by season                        | group.scanunits.1, R8 | `TestGroupContract_ScanUnits`                        |
| 4   | Unit episodes carry the snapshot item's ID, name, path, size and mtime           | group.scanunits.2, R8 | `TestGroupContract_EpisodeIdentity`                  |
| 5   | The digest changes on any episode identity, parameter or skipper-version change   | digest.1, S7          | `TestDigestContract`                                 |
| 6   | The digest ignores snapshot order                                                | digest.2              | `TestDigestContract_Order`                           |
| 7   | `DefaultParams` equals the README series parameter defaults                      | defaultparams.1       | `TestDefaultParams`                                  |
| 8   | A zero window selects `full`, any other window `headtail`                        | params.scanmode.1     | `TestParams_ScanMode`                                |
| 9   | Gates are green at phase start and twice at phase end                            | —                     | `make qa` and the five gate commands                 |
| 10  | Recursive watcher emissions carry the statted file size and mtime                | watcher.checkfile.1, item.size.1, item.modtime.1, S8 | `TestRecursiveWatcher_CheckFileIdentity` |
| 11  | Loading persisted items refreshes size and mtime from the underlying path        | store.loadpersisteditems.1, item.size.1, item.modtime.1, S8 | `TestStore_LoadPersistedItemsFileIdentity` |
| 12  | A bare re-store preserves stored ID and metadata but accepts incoming file identity | store.store.1, item.size.1, item.modtime.1, S8 | `TestStore_BareRestoreIdentity` |

## Test cases

| Test                                   | Level          | Proves             | Given                                                           | Then                                                                    | Must not                                        |
| -------------------------------------- | -------------- | ------------------ | --------------------------------------------------------------- | ----------------------------------------------------------------------- | ----------------------------------------------- |
| `TestGroupContract_Series`             | contract suite | group.series.1, S1 | snapshot with two shows, two seasons, extras, a movie, an image | shows by lower-cased name, seasons by number, episodes by number        | include an extra, a movie or a non-video item   |
| `TestGroupContract_SeriesOrder`        | contract suite | group.series.2     | one season with episodes 2, 1 and 1                             | 1, 1, 2 with the tied pair in snapshot order                            | reorder tied episodes                           |
| `TestGroupContract_ScanUnits`          | contract suite | group.scanunits.1  | a show with seasons 2 and 1, episodes 3, 1                      | units (key,1) then (key,2); episodes 1 then 3                           | merge two seasons into one unit                 |
| `TestGroupContract_ScanUnitsPartition` | contract suite | group.scanunits.3  | snapshot with episodes, an extra, a movie, an image             | the episode set of Series equals the episode set of ScanUnits           | drop or duplicate an episode                    |
| `TestGroupContract_EpisodeIdentity`    | contract suite | group.scanunits.2  | items built in memory with size 1234 and mtime T                | the episode carries 1234 and T, the item path and the trimmed show name | stat the file or call the store                 |
| `TestGroupContract_ShowKey`            | contract suite | group.scanunits.2  | show names "Stargate SG-1" and " stargate sg-1 "                | one unit set, ShowKey `stargate sg-1`                                   | create two shows for one key                    |
| `TestDigestContract_Identity`          | contract suite | digest.1, S7       | same unit, one episode's mtime (then size, then ID) changed     | three pairwise-different digests                                        | hash only the show key                          |
| `TestDigestContract_Params`            | contract suite | digest.1, S7       | same unit, one parameter field changed per case                 | a different digest per field                                            | skip any field of `Params`                      |
| `TestDigestContract_ScanMode`          | contract suite | digest.1, digest.2 | head/tail window and the zero window on one unit                | different digests, and `Digest` is stable across calls                  | ignore the window                               |
| `TestDigestContract_Order`             | contract suite | digest.2           | the same episodes in snapshot order and reversed                | one digest                                                              | depend on slice order                           |
| `TestDigestContract_SkipperVersion`     | contract suite | digest.1           | skipperVersion 1 and 2                                           | different digests                                                       | hard-code the skipper version                    |
| `TestDefaultParams`                    | unit           | defaultparams.1    | —                                                               | every field equals the README table default                             | drift from the README parameter table           |
| `TestParams_ScanMode`                  | unit           | params.scanmode.1  | zero window; 480/240; 480/0; 0/240                              | `full`; `headtail`; `headtail`; `headtail`                              | return a third value or an empty string         |
| `TestShowsHandler_ThroughSeriesGroup`  | unit           | newgroup.1, S1     | a snapshot served by `media`'s shows handler                    | body identical to the same snapshot through `series.NewGroup().Series`  | keep a second grouping path in `internal/media` |
| `TestRecursiveWatcher_CheckFileIdentity` | unit         | watcher.checkfile.1, item.size.1, item.modtime.1, S8 | a supported temporary media file with known size and mtime | the emitted item carries that size and mtime | emit zero values or stat a different path |
| `TestStore_LoadPersistedItemsFileIdentity` | unit       | store.loadpersisteditems.1, item.size.1, item.modtime.1, S8 | a persisted item with stale identity and a stattable underlying path | the loaded snapshot carries the path's current size and mtime | retain stale persisted values |
| `TestStore_BareRestoreIdentity`        | unit           | store.store.1, item.size.1, item.modtime.1, S8 | a stored item with ID and metadata, then the same path with empty ID and new size and mtime | the snapshot keeps the stored ID and metadata and carries the incoming size and mtime | discard metadata or retain stale size and mtime |

## Error management

| Failure                                                     | Expected outcome                                                 | Test                          |
| ----------------------------------------------------------- | ---------------------------------------------------------------- | ----------------------------- |
| Item file name and metadata carry no season or episode      | The item is in no show and in no unit; it is a movie or unlisted | `TestGroupContract_Series`    |
| Item metadata is malformed JSON                             | Treated as absent metadata; the file name decides                | `TestGroupContract_Series`    |
| Two items share one (show, season) but the same episode no. | Both stay in the unit, ordered by ID                             | `TestGroupContract_ScanUnits` |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

None.

## Implementation notes

| Run   | Commit  | Command                                                              | Result                                          |
| ----- | ------- | -------------------------------------------------------------------- | ----------------------------------------------- |
| start | c55ed0e | `go build -o kinoview .`                                             | exit 0                                          |
| start | c55ed0e | `make qa`                                                            | exit 0, 25 packages ok, 25 dupl clone groups    |
| start | c55ed0e | `node cmd/serve/frontend_test/{cues,engine,splash}.test.js`          | exit 0, all assertions passed, 40/40 engine     |
| start | c55ed0e | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| replan | —      | A01 · maintainer option A                                            | Add `model.Item` fields and watcher/store ingest contract; reset phase 1 |
| start | c55ed0e | `go build -o kinoview .`                                             | exit 0                                          |
| start | c55ed0e | `make qa`                                                            | exit 0, 25 packages ok, 25 dupl clone groups    |
| start | c55ed0e | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| start | c55ed0e | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| start | c55ed0e | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| start | c55ed0e | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| end | c55ed0e+wip | `make qa` | exit 2, pass 2: storage `Test_AddToClassificationQueue_dedup_concurrent` failed under host load (~19 on 8 cores) |
| fix-start | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                          |
| fix-start | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups    |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| fix-end | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                          |
| fix-end | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups    |
| fix-end | c55ed0e+wip | `go test ./internal/media/storage -run Test_AddToClassificationQueue_dedup_concurrent -race -count=20 -shuffle=on -timeout=120s` | exit 0, 20/20 shuffled race runs ok |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| start | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                          |
| start | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups    |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| end | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                          |
| end | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups    |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| end | c55ed0e+wip | `go build -o kinoview .` (pass 2)                                    | exit 0                                          |
| end | c55ed0e+wip | `make qa` (pass 2)                                                   | exit 0, 24 packages ok, 25 dupl clone groups    |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` (pass 2)                 | exit 0, all assertions passed                   |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` (pass 2)               | exit 0, 40/40 engine tests passed               |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` (pass 2)               | exit 0, all assertions passed                   |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2)                 | exit 0, lab smoke ok                            |
| fix-start | c55ed0e+wip | `go build -o kinoview .`                                         | exit 0                                          |
| fix-start | c55ed0e+wip | `make qa`                                                        | exit 0, 24 packages ok, 25 dupl clone groups    |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                      | exit 0, all assertions passed                   |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                    | exit 0, 40/40 engine tests passed               |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                    | exit 0, all assertions passed                   |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                      | exit 0, lab smoke ok                            |
| fix-end | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                          |
| fix-end | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups    |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                   |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed               |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                   |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                            |
| fix-end | c55ed0e+wip | `go test ./internal/media -run 'TestShows\|TestSeriesParserAgreement\|Test_extractShowMetadata\|Test_parseSeasonEpisodeFromPath' -count=1` | exit 0, all passed                              |
| fix-end | c55ed0e+wip | `go test ./internal/series -count=1`                                 | exit 0, contract suite green                    |
| fix-end | c55ed0e+wip | `go test ./internal/media/watcher -run TestRecursiveWatcher_CheckFileIdentity -v -count=1` | exit 0, subtests `watcher.checkfile.1`, `item.size.1`, `item.modtime.1` pass |
| fix-end | c55ed0e+wip | `go test ./internal/media/storage -run 'TestStore_LoadPersistedItemsFileIdentity\|TestStore_BareRestoreIdentity' -v -count=1` | exit 0, subtests `store.loadpersisteditems.1`, `store.store.1`, `item.size.1`, `item.modtime.1` pass |

Andon: A01 (design andon) pulled before any code was written: `series.Episode.Size` and `series.Episode.ModTime` have no source on `model.Item`. A02 (quality andon) pulled at end gates: see README findings.

Surprises:

- A02's polling fix in `internal/media/storage/classification_test.go` held both end passes under host load (~11-29 on 8 cores); no new fixed-sleep flake appeared.
- Acceptance tests were re-verified by name before the end passes: `internal/series` contract suite, `internal/media` shows handler, watcher identity, store identity.
- Review round 1 fixes (R1-01..R1-04) kept the interface untouched: the `SubtitlePaths` doc comment is restored in `internal/model/item.go`, `TestSeriesParserAgreement` pins `internal/media`'s file-name parser to `series.Group`, the `item.size.1`/`item.modtime.1` subtests name both field clauses in the watcher and store identity tests, and `AGENTS.md` lists `internal/series`.

## Review findings

### Review 1, 2026-12-27

Round 1 · verdict Ready · gates run twice, all green (see README session journal).

Findings (all minor; none reopens the phase):

- [x] **R1-01** (minor) — `internal/model/item.go:45`: the phase deleted the pre-existing doc comment on `SubtitlePaths` ("user-specified absolute paths ... .srt/.vtt/.sub/.ass/.ssa", the contract of the 2026-07-23 subtitle-association worklog). The field's behaviour is unchanged and this phase's `Removes` is `None`, so the deletion is an unintended documentation loss. Restore the comment; the `Item` field tokens stay identical to the Interface block.
- [x] **R1-02** (minor) — `internal/media/index_handlers_shows.go:22-131`: the show-name/season/episode parser (`showREs`, `extractShowNameFromPath`, `parseSeasonEpisodeFromPath`, `extractShowMetadata`) is now a verbatim second copy of `internal/series/group.go:20-27,184-281` (`showPatterns`, `showNameFromPath`, `positionFromPath`, `showMetadata`), kept alive only by `internal/media/suggestion_view.go:23-24` for `SuggestionView`. The grouping path itself is single (R1 holds for the shows page), but the parser halves can drift with no test pinning them together. Route `internal/media`'s positions through `series.Group` (or share one parser) or add a test that both parsers agree on the pattern table.
- [x] **R1-03** (minor) — clauses `item.size.1` and `item.modtime.1` are asserted by `TestRecursiveWatcher_CheckFileIdentity` (`internal/media/watcher/watcher_recursive_test.go:150`), `TestStore_LoadPersistedItemsFileIdentity` (`internal/media/storage/store_test.go:1097`) and `TestStore_BareRestoreIdentity` (`internal/media/storage/store_test.go:1158`), but no test names those IDs: the subtest names carry only `watcher.checkfile.1`, `store.loadpersisteditems.1` and `store.store.1`. Every `series` clause is named through the interface; these two field clauses are not. Name each in a subtest.
- [x] **R1-04** (minor) — `AGENTS.md` Package Map (`internal/` tree) lists every other package but not the new `internal/series` that this phase created; the phase that adds a package updates the map.

### Verified good

- `series.NewGroup().Series` reproduces the pre-existing `media.buildSeries` behaviour (same four file-name patterns and stem normalisation, metadata-first positioning, extra/non-video filtering, shows ordered by lower-cased name, seasons by number, episode ties kept in snapshot order) — `TestGroupContract_Series*`, `TestGroupContract_SeriesOrder`, `Test_showsHandler`, `TestShowsHandler_ThroughSeriesGroup`; S1 holds.
- `ScanUnits` is one unit per (show, season), ordered by ShowKey then Season, episodes by number then ID, and it is built from the same `Series` grouping, so the partition of `Series` episodes and unit episodes is exact and no movie, extra or non-video item enters a unit — `TestGroupContract_ScanUnits`, `TestGroupContract_ScanUnitsPartition` (group.scanunits.1/.3).
- Episode identity is copied from the snapshot `model.Item` and the path is never statted (`group.scanunits.2`, `TestGroupContract_EpisodeIdentity`); S8's ingest split holds on all three paths — watcher `checkFile` fills both from its single `os.Stat` (one emission site), `loadPersistedItems` refreshes both from the stat of the underlying path before the empty-ID skip and returns without touching the cache when the stat fails, and a bare `Store` re-store keeps the stored ID and metadata while taking the incoming size and mtime.
- `Digest` hashes the show key, season, episodes sorted by ID (ID, size, UTC RFC3339Nano mtime), the scan mode, the whole `Params` value and `skipperVersion`; it is pure (no I/O, no clock) and independent of `unit.Episodes` order — `TestDigestContract_Identity/Params/ScanMode/Order/SkipperVersion` (digest.1, digest.2). Episode name/path/season/episode-number are deliberately excluded, matching the README glossary; `DefaultParams` matched the README series table field for field (`TestDefaultParams`).
- The public surface of `internal/series` is exactly the signed Interface block — `Window`, `Episode`, `ScanUnit`, `Params`, `Group`, `DefaultParams`, `Params.ScanMode`, `Digest`, `NewGroup` — with no extra exported member, and `model.Item`, `watcher.checkFile`, `store.loadPersistedItems`, `store.Store` match their interface declarations token for token.
- Error-management rows all have live subtests: no season/episode in name or metadata → no show, malformed metadata JSON → treated as absent and the file name decides, two items sharing (show, season, episode number) → both kept, ordered by ID.

### Review 18, 2026-12-27

Round 18 · verdict Ready · post-rename review of node 1 (`editor`→`skipper`) ·
gates run twice in two different random orders, all green (see README session
journal).

Findings: none.

- R1-01, R1-02, R1-03, R1-04 verified still closed: the `SubtitlePaths` doc
  comment is back in `internal/model/item.go:49-52`,
  `TestSeriesParserAgreement` (`internal/media/index_handlers_shows_test.go:646`)
  pins the two file-name parsers, the `item.size.1`/`item.modtime.1` subtests
  exist in the watcher and both store identity tests, and `AGENTS.md:104-114`
  lists `internal/series`.

### Verified good

- The written interface still matches the signed `Interface` block token for
  token after gofmt: the `internal/series/identity.go` declarations diff clean
  against the block (`go doc -all ./internal/series` adds only the members of
  phases 2–5), and `internal/model/item.go`, `watcher.checkFile`,
  `store.loadPersistedItems` and `store.Store` match their blocks. No extra
  exported member: `digestEpisode`, `digestPayload`, `digestOf`,
  `digestEpisodes`, `canonicalModTime`, `showPattern(s)`, `group`/`newGroup`
  stay unexported.
- The rename is complete on this node: `Digest(unit ScanUnit, p Params,
  skipperVersion int)` (`identity.go:144`), the digest JSON field
  `skipperVersion` (`digest.go:25`), the doc comment clause
  `digest.1 … or in skipperVersion` (`identity.go:137-141`) and the contract
  test `TestDigestContract_SkipperVersion` (`identity_contract_test.go:472`,
  subtest `digest.1 the skipper version participates in the digest`) all agree
  with the phase `Interface` block, the `## series`/`## skipper` parameter
  tables and the README glossary; a case-insensitive search of the tree finds
  `editor` nowhere in Go, JS or AGENTS.md, only in the README rename journal
  line and the phase 12/13 rename notes. The digest payload is hashed and
  stored only as an opaque hex digest (`runtime.go:309,345`), so the JSON field
  rename cannot strand a persisted state file.
- Every clause of this phase's interface block is named by a live test through
  the interface: `group.series.1/2` and `group.scanunits.1/2/3`
  (`identity_contract_test.go`), `defaultparams.1` (`TestDefaultParams`),
  `params.scanmode.1` (`TestParams_ScanMode`), `digest.1/2`
  (`TestDigestContract_Identity/Params/ScanMode/Order/SkipperVersion`),
  `newgroup.1` (`TestShowsHandler_ThroughSeriesGroup`), plus
  `watcher.checkfile.1` and `store.loadpersisteditems.1`/`store.store.1` in the
  repository tests.
- The contract suite runs `Digest` and `Group` over the one real
  implementation (`contractImplementations`, `identity_contract_test.go:18-26`);
  no fake stands in for a child.
