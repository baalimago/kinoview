# Phase 6 — Skippable writer

**Parent:** skippable · **Class:** contract · [README](README.md)

## Goal

One writer that replaces the whole skippable annotation set of a scan unit on the items themselves, validates every episode before it changes anything, and is the only path that can change stored segments.

## Interface

Written to `internal/model/skippable.go` (types), `internal/agents/interfaces.go` (the writer contract) and `internal/media/storage/skippable.go` (the implementation on the store).

```go
package model

// SkippableKind is the kind of a skippable interval. The set is closed: the six
// kinds below and no other value. (K1, K5)
type SkippableKind string

const (
	SkippableRecap   SkippableKind = "recap"
	SkippableIntro   SkippableKind = "intro"
	SkippableCredits SkippableKind = "credits"
	SkippablePreview SkippableKind = "preview"
	SkippableBumper  SkippableKind = "bumper"
	SkippableOther   SkippableKind = "other"
)

// SkippableSegment is one half-open [StartSec, EndSec) interval of an episode
// with the kind the skipper gave it. (K1)
type SkippableSegment struct {
	StartSec float64       `json:"startSec"`
	EndSec   float64       `json:"endSec"`
	Kind     SkippableKind `json:"kind"`
}
```

`model.Item` gains one persisted field beside `Metadata`, `json:"skippable,omitempty"`:

```go
	// Skippable is the validated annotation set of this item, written only by
	// agents.SkippableWriter and readable by every read path. (R4)
	Skippable []SkippableSegment `json:"skippable,omitempty"`
```

```go
package agents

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
```

The store that `indexer` and `serve` already hold implements the interface: `func (s *store) SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error` in `internal/media/storage/skippable.go`, and `store.Store` keeps the stored `Skippable` list the way it keeps `Metadata`.

Consumes: `model.Item` (repository); the store value built by `storage.NewStore` (repository).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                              | Proof                                    |
| --- | -------------------------------------------------------------------------------- | ----------------------------------- | ---------------------------------------- |
| 1   | A valid write sets the listed episodes and clears the rest of the unit           | skippablewriter.setskippable.4, E2  | `TestSkippableWriterContract_Replace`     |
| 2   | An invalid segment is refused and nothing changes anywhere                        | skippablewriter.setskippable.2, skippablewriter.setskippable.3, K1 | `TestSkippableWriterContract_Validation` |
| 3   | Adjacent segments are accepted; overlapping, unsorted, empty, negative and non-finite ones are not | skippablewriter.setskippable.2, K1 | `TestSkippableWriterContract_Validation` |
| 4   | An unknown kind is refused                                                        | skippablewriter.setskippable.2, K5  | `TestSkippableWriterContract_Validation`  |
| 5   | An unknown item ID, or an entry outside the unit, is refused                      | skippablewriter.setskippable.6, skippablewriter.setskippable.1, K3 | `TestSkippableWriterContract_Refusals` |
| 6   | Storing or re-scanning an item preserves its segments, with and without an ID      | skippablewriter.setskippable.5, R4, K3 | `TestSkippableWriterContract_PreserveOnStore` |
| 7   | Segments survive a restart                                                        | skippablewriter.setskippable.5, R4  | `TestSkippableWriterContract_SurvivesRestart` |
| 8   | One invalid episode leaves the other episodes of the same call unchanged           | skippablewriter.setskippable.3, K3  | `TestSkippableWriterContract_AllOrNothing` |
| 9   | Gates are green at phase start and twice at phase end                             | —                                    | `make qa` and the five gate commands      |

## Test cases

| Test                                            | Level          | Proves                                     | Given                                                             | Then                                                                 | Must not                                        |
| ----------------------------------------------- | -------------- | ------------------------------------------ | ----------------------------------------------------------------- | -------------------------------------------------------------------- | ----------------------------------------------- |
| `TestSkippableWriterContract_Replace`            | contract suite | skippablewriter.setskippable.1, skippablewriter.setskippable.4, E2 | a unit of three episodes, segments for two         | the two carry exactly the new segments, the third carries none        | touch an item outside `ids`                     |
| `TestSkippableWriterContract_Clear`              | contract suite | skippablewriter.setskippable.1             | an already annotated unit, then `entries` empty                   | the stored segments are empty for every id                            | keep a stale segment                            |
| `TestSkippableWriterContract_Validation`         | contract suite | skippablewriter.setskippable.2, K1, K5     | one case per violation: end ≤ start, negative start, NaN, Inf, kind `"ad"`, unsorted pair, overlapping pair, empty segment | an error per case, cache and disk unchanged                            | silently drop the offending segment             |
| `TestSkippableWriterContract_Adjacent`           | contract suite | skippablewriter.setskippable.2, K1         | `[10,20)` then `[20,30)` in one episode                            | accepted and stored in order                                         | refuse a zero-length gap                        |
| `TestSkippableWriterContract_Refusals`           | contract suite | skippablewriter.setskippable.1, skippablewriter.setskippable.6, K3 | an unknown item ID in `ids`; an entry whose ID is not in `ids` | an error per case and nothing changed                                 | insert the unknown item                         |
| `TestSkippableWriterContract_AllOrNothing`       | contract suite | skippablewriter.setskippable.3, K3          | three episodes, the second one invalid                             | an error; the first and third keep their previous segments on disk    | write the valid two first                       |
| `TestSkippableWriterContract_PreserveOnStore`    | contract suite | skippablewriter.setskippable.5, R4, K3      | an annotated item re-stored without an ID and again with its ID    | both stores keep the stored segments                                  | clear segments because an incoming item had none |
| `TestSkippableWriterContract_SurvivesRestart`    | contract suite | skippablewriter.setskippable.5, R4          | write, then a fresh store over the same directory                  | the snapshot carries the same segments                                | re-derive segments from anything on load        |
| `TestSkippableWriterContract_UnwritableStore`    | contract suite | skippablewriter.setskippable.3              | the store path of one item replaced by a directory                 | an error; the cache keeps the previous segments                       | leave half the unit persisted                   |

## Error management

| Failure                                            | Expected outcome                                                       | Test                                       |
| -------------------------------------------------- | ----------------------------------------------------------------------- | ------------------------------------------ |
| Segment with `endSec <= startSec`, a non-finite bound, or `startSec < 0` | error naming the item and the segment; nothing written     | `TestSkippableWriterContract_Validation`   |
| Unknown kind                                       | error naming the kind; nothing written                                  | `TestSkippableWriterContract_Validation`   |
| Unsorted or overlapping segments in one episode    | error naming the item; nothing written                                  | `TestSkippableWriterContract_Validation`   |
| Entry for an item ID outside `ids`                 | error naming the ID; nothing written                                    | `TestSkippableWriterContract_Refusals`     |
| Unknown item ID in `ids`                           | error naming the ID; nothing written                                    | `TestSkippableWriterContract_Refusals`     |
| Store file cannot be written                       | error; cache and the other store files unchanged                        | `TestSkippableWriterContract_UnwritableStore` |

## Golden diff

None.

## Removes

None.

## Local facts

- Segments live on the item (its store JSON file), not in a separate annotations file, so R4's survival across restarts is the store's own persistence.
- The store keeps `Skippable` when `Store` merges an existing item, the same way it keeps `Metadata`.

## Human required

None.

## Implementation notes

| Run   | Commit      | Command                                     | Result                                                                                                                                              |
| ----- | ----------- | ------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- |
| start | c55ed0e+wip | `go build -o kinoview .`                    | exit 0                                                                                                                                              |
| start | c55ed0e+wip | `make qa`                                   | run 1 exit 0 (23 packages ok, 25 dupl clone groups); run 2 FAIL `internal/media TestCascade_TTLExpiry` (`TempDir RemoveAll cleanup: directory not empty`) |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed                                                                                                                       |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40                                                                                                                                     |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed                                                                                                                     |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok                                                                                                                                |
| fix-start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-end | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` and `lab.smoke.js` | exit 0 (cues ok, engine 40/40, splash ok, lab smoke ok) |
| start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| start | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| end | c55ed0e+wip | `go build -o kinoview .` | exit 0 (pass 1), exit 0 (pass 2) |
| end | c55ed0e+wip | `make qa` | pass 1 exit 0, pass 2 exit 0; 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media/storage 84.1% cover |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0 (pass 1), exit 0 (pass 2), all assertions passed |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0 (pass 1), exit 0 (pass 2), 40/40 |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0 (pass 1), exit 0 (pass 2), all assertions passed |
| end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0 (pass 1), exit 0 (pass 2), lab smoke ok |
| end | c55ed0e+wip | `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -v -count=1` | 9/9 ok |
| end | c55ed0e+wip | `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -race -count=3 -shuffle=on -timeout=120s` | exit 0 |
| fix-start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-start | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-end | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-end | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups, internal/media/storage 84.0% cover |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-end | c55ed0e+wip | `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -race -count=3 -shuffle=on -timeout=120s` | exit 0 (10/10 subtests) |

Andon: A04 closed.
Surprises:

- `make qa` passed on the first start-gate run and failed on a second run of the same gate on a foreign test (`internal/media TestCascade_TTLExpiry`: a trailing `runCascade` stores `suggestions.json` into `t.TempDir()` while cleanup removes it, `Indexer.Close` does not await it), so no phase 6 code was written.
- `loadPersistedItems` stats every persisted item's `Path` and drops the store file of a missing media file, so the restart contract test gives its episodes real files beside the store directory.
- Asserting a cleared store file carries no segments cannot be done by searching the file text for `skippable`: `t.TempDir()` embeds the lowercased subtest name, which carries the clause IDs. The test decodes the JSON and checks for the key.

## Review findings

### Review 6, 2026-12-27

- **R6-01 (major)** `internal/media/storage/store.go:607-624` and `internal/media/storage/classification.go:310,313`: the store keeps `Skippable` when `Store` merges an existing item (clause `skippablewriter.setskippable.5`, K3), but two other write paths bypass `Store` and persist a whole `model.Item` value captured earlier — `UpdateMetadata` (store.go:607-624, the agent-facing `MetadataManager`) and the classification delegator's `s.store(r.item)` (classification.go:310, 313). Such an item carries `Skippable: nil`, so the write erases the stored segments in the cache and on disk.
  - Failure scenario: `stale, _ := s.GetItemByID(id)` (no segments) → `SetSkippable(ids, {id: [0-45 recap]})` → `UpdateMetadata(stale, `{"genre":"scifi"}`)`; afterwards `Snapshot()` and the store file for `id` both carry no segments. Reproduced with a throwaway subtest in this review for both sinks (`cache=[] disk=[]` after the metadata update and after `s.store(stale)`). K3 says only a skippable write changes stored segments and clause `.5` says `SetSkippable` is the only path; a metadata update or a late classification result silently discards the skipper's whole annotation set.
  - Checklist: [ ] preserve the stored `Skippable` on every path that persists an item — e.g. in `s.store` (store.go:413) keep `existing.Skippable` the way `Store` keeps `Metadata`, since `SetSkippable` persists through `commitSkippable` and never calls `s.store` — and add a contract subtest naming `skippablewriter.setskippable.5` proving a metadata update and a re-store of an item captured before the write leave the segments intact.
- Verified-good notes:
  - The three Interface blocks match `internal/model/skippable.go`, `internal/model/item.go` and `internal/agents/interfaces.go` token-for-token, and no new member is exported beyond the declared ones (`var _ agents.SkippableWriter = (*store)(nil)` pins the implementation).
  - `SetSkippable` holds `cacheMu` over plan+write and swaps the cache only once every file has landed; validation (finite, `0 <= start < end`, closed kind set, sorted, non-overlapping, adjacent allowed) runs before any write and every error names the item and the segment (or the offending ID/kind).
  - `commitSkippable` remembers a backup only after a successful write, which is sound: `writeSkippableFile` writes a temp file and renames, so a failed write cannot have replaced the target; the restore set is therefore complete.
  - Caveat: `writeSkippableFile` lands store files with mode `0600` (`os.CreateTemp`) where `persistToDisk` uses `0644`; content is identical (same `json.NewEncoder(...).Encode`), and the restore path also lands `0600`.
  - Coverage: contract suite 9/9; `skippable.go` `SetSkippable`, `validateSkippable`, `validateSkippableSegment`, `copySkippable` 100%, `commitSkippable` 77.8%, `writeSkippableFile` 50% (the write-error branch and `skippableRestore.run`'s `!existed` branch are not exercised); `internal/media/storage` 83.8%.
  - No earlier phase file or interface was weakened: `internal/series/` is untouched since phase 5, the `store.go` diff adds only the `Skippable` copy beside `Metadata`, and `interfaces.go` only gains `SkippableWriter`.

### Review 7, 2026-12-27

Findings: None. R6-01 verified resolved.

- **R6-01 resolved** `internal/media/storage/store.go:413-425` and
  `internal/media/storage/skippable_contract_test.go:477-521`: `store` now takes
  the cached item's `Skippable` before it swaps the item in and persists it, so
  every whole-item persist path — `Store`, `UpdateMetadata`, the classification
  delegator's `s.store(r.item)` (classification.go:310, 313) and the two
  classification resets (`item_updater.go:41,67`) — keeps the stored segments.
  `commitSkippable` is the only writer that sets segments and never calls
  `store`, so `SetSkippable` stays the one mutation path (clause
  `skippablewriter.setskippable.5`, K3). The new contract subtest
  `skippablewriter.setskippable.5 K3 a metadata update and a re-store of an item
  captured before the write keep the segments` reproduces the R6-01 scenario:
  `GetItemByID` before the write → `SetSkippable` → `UpdateMetadata(stale, …)`
  and `s.store(stale)`; cache and disk both still carry `[0,45) recap` and
  `[300,360) credits`, the metadata merge landed, and the unlisted episode stays
  empty.
- Verified-good notes:
  - `SetSkippable` remains the only path that changes stored segments: a repo
    grep for `\.Skippable` shows two reads (`store.go:422`, `store.go:555`) and
    one write (`skippable.go:75`), and the only store-file writers in the
    package are `persistToDisk` (reachable only from `store`/`flushDirty`, both
    of which read the cache copy) and `writeSkippableFile` (reachable only from
    `commitSkippable`).
  - The preservation is not defeated by the deferred-write window or the store
    directory watcher: `store` keeps the cache entry carrying the segments so a
    later `flushDirty` re-persists them, `commitSkippable` updates the cache
    under `cacheMu` so a later flush agrees with the file it wrote, and
    `requeueExternalReset` only touches `Metadata`/classification fields in the
    cache.
  - Caching the guard in `s.store` rather than in `Store` keeps the invariant
    independent of which caller captures the item, and the two assignments
    share a slice that no code path mutates in place (`copySkippable` copies on
    every write; validation only reads).
  - Interfaces unchanged since round 6 and still token-for-token with the
    `Interface` block (`internal/model/skippable.go`, `model.Item.Skippable`,
    `agents.SkippableWriter`).
  - A minor doc lag, recorded as a note only: the `Local facts` bullet ("The
    store keeps `Skippable` when `Store` merges an existing item, the same way
    it keeps `Metadata`") still describes just the `Store` path; the wider
    invariant is now documented in the `store` comment at `store.go:415-420`.
  - Coverage unchanged/healthy: contract suite 10/10 subtests per
    implementation; `skippable.go` `SetSkippable`, `validateSkippable`,
    `validateSkippableSegment`, `copySkippable` 100%, `planSkippable` 96.0%,
    `commitSkippable` 77.8%; `internal/media/storage` 84.2% / 84.0% across the
    two `make qa` passes.