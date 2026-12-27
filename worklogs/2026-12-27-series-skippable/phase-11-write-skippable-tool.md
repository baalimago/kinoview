# Phase 11 — Write skippable tool

**Parent:** skipper · **Class:** contract · [README](README.md)

## Goal

The skipper's only write path: `series_write_skippable` accepts one complete annotation set for the bound scan unit, validates it before anything changes, and replaces the unit's segments in one call.

## Interface

Written to `internal/agents/tools/series_write_skippable.go`.

```go
package tools

import (
	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesWriteSkippableTool struct {
	unit   series.ScanUnit
	writer agents.SkippableWriter
}

// NewSeriesWriteSkippableTool returns the tool bound to one scan unit.
//  (newwriteskippable.1) A unit with no episodes or a nil writer is an error.
//  (E1)
func NewSeriesWriteSkippableTool(unit series.ScanUnit, writer agents.SkippableWriter) (*seriesWriteSkippableTool, error)

// Specification describes the tool to the model.
//  (writeskippable.specification.1) The name is exactly "series_write_skippable";
//  the input is an object with one required array `episodes` of
//  {itemId, segments:[{startSec, endSec, kind}]}, where kind is one of the six
//  kinds and an episode the model does not list is cleared. (E1, K1)
func (t *seriesWriteSkippableTool) Specification() models.Specification

// Call replaces the whole scan-unit annotation set.
//  (writeskippable.call.1) input.episodes is the complete set for the bound
//  unit: every itemId must be an episode of the unit and appear at most once,
//  every kind must be one of the six kinds, and every entry is validated
//  before any change. An item id outside the unit, a duplicate id, an unknown
//  kind or a malformed entry is refused with an error. (E1, K1)
//  (writeskippable.call.2) An accepted write calls SkippableWriter.SetSkippable
//  once with every episode id of the unit and only the listed entries, so a
//  listed episode is set and an unlisted episode of the unit is cleared.
//  (E2, R3)
//  (writeskippable.call.3) An accepted write returns {"written":n,"cleared":m}
//  and is the only outcome that lets an analysis succeed. (E2)
//  (writeskippable.call.4) A refused or failed write returns the error and
//  changes nothing: no segment of the unit is left half-written by this tool.
//  (R3)
//  (writeskippable.call.5) An empty `episodes` list is a valid write that
//  clears the whole scan unit. (R3, E2)
//  (writeskippable.call.6) The tool does not fingerprint, scan or render: it
//  writes what it is given. (E6)
func (t *seriesWriteSkippableTool) Call(input models.Input) (string, error)
```

Consumes: `series.ScanUnit` (phase 1); `agents.SkippableWriter`, `model.SkippableSegment`, `model.SkippableKind` (phase 6); `models.LLMTool`, `models.Input`, `models.Specification` (clai).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                            | Proof                                       |
| --- | -------------------------------------------------------------------------------- | --------------------------------- | ------------------------------------------- |
| 1   | A listed episode is set and an unlisted episode of the unit is cleared in one call | writeskippable.call.2, E2         | `TestSeriesWriteSkippableTool_WritesSet`      |
| 2   | The returned body counts the written and cleared episodes                         | writeskippable.call.3, E2         | `TestSeriesWriteSkippableTool_WritesSet`      |
| 3   | An item id outside the unit is refused with no write                              | writeskippable.call.1, E1         | `TestSeriesWriteSkippableTool_Refusals`       |
| 4   | A duplicate id, an unknown kind and a malformed entry are refused with no write    | writeskippable.call.1, K1         | `TestSeriesWriteSkippableTool_Refusals`       |
| 5   | A writer error leaves nothing changed and is returned unchanged                    | writeskippable.call.4, R3         | `TestSeriesWriteSkippableTool_WriterError`    |
| 6   | An empty list clears the whole unit                                                | writeskippable.call.5, E2         | `TestSeriesWriteSkippableTool_ClearsAll`      |
| 7   | The tool neither fingerprints, scans nor renders                                   | writeskippable.call.6, E6         | `TestSeriesWriteSkippableTool_NoOtherWork`    |
| 8   | The schema names the tool and requires the `episodes` array                        | writeskippable.specification.1, E1, K1 | `TestSeriesWriteSkippableTool_Specification` |
| 9   | Gates are green at phase start and twice at phase end                             | —                                 | `make qa` and the five gate commands        |

## Test cases

| Test                                             | Level | Proves                              | Given                                                              | Then                                                                          | Must not                                    |
| ------------------------------------------------ | ----- | ----------------------------------- | ------------------------------------------------------------------ | ------------------------------------------------------------------------------ | ------------------------------------------- |
| `TestSeriesWriteSkippableTool_WritesSet`          | unit  | writeskippable.call.2, writeskippable.call.3, E2 | a unit of three episodes, segments for two                          | one SetSkippable call with all three ids and two entries; body `{"written":2,"cleared":1}` | call the writer once per episode            |
| `TestSeriesWriteSkippableTool_Refusals`           | unit  | writeskippable.call.1, E1, K1       | one case each: id outside the unit, duplicate id, kind `"ad"`, segment before 0, `endSec` under `startSec`, entry without segments | an error per case and zero writer calls                                        | write the valid entries                     |
| `TestSeriesWriteSkippableTool_WriterError`        | unit  | writeskippable.call.4, R3           | a writer refusing the set                                          | the writer's error returned and no body                                         | report success after a failed write         |
| `TestSeriesWriteSkippableTool_ClearsAll`          | unit  | writeskippable.call.5, E2           | `episodes` empty and `episodes` absent                              | both accepted: every episode id of the unit is cleared                          | treat an empty list as a no-op              |
| `TestSeriesWriteSkippableTool_NoOtherWork`        | unit  | writeskippable.call.6, E6           | the tool wired with only a writer                                   | no other dependency exists to call and the body is written without any scan      | scan or render on a write                   |
| `TestSeriesWriteSkippableTool_Specification`      | unit  | writeskippable.specification.1, E1, K1 | the constructed tool                                               | name `series_write_skippable`, required `episodes`, the six kinds named          | leave the kind set open                     |
| `TestNewSeriesWriteSkippableTool_NilDeps`         | unit  | newwriteskippable.1                 | a nil writer and an empty unit                                     | a constructor error per case                                                    | panic on Call                               |

## Error management

| Failure                                 | Expected outcome                                              | Test                                          |
| --------------------------------------- | -------------------------------------------------------------- | --------------------------------------------- |
| Item id outside the bound unit          | error naming the id, no write                                  | `TestSeriesWriteSkippableTool_Refusals`       |
| The same item id listed twice           | error naming the id, no write                                  | `TestSeriesWriteSkippableTool_Refusals`       |
| Unknown kind                            | error naming the kind, no write                                | `TestSeriesWriteSkippableTool_Refusals`       |
| Segment with an invalid interval        | error naming the episode, no write                             | `TestSeriesWriteSkippableTool_Refusals`       |
| The writer refuses or fails             | the writer's error returned, nothing changed                   | `TestSeriesWriteSkippableTool_WriterError`    |
| `episodes` is not a list                | error naming the field, no write                               | `TestSeriesWriteSkippableTool_Refusals`       |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

None.

## Implementation notes

| Run   | Commit      | Command                                                                                                                                                                                                                              | Result                                                                                                                                                                                                                                                                                                                                                                                                                         |
| ----- | ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| start | c55ed0e     | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` · `node cmd/serve/frontend_test/lab.smoke.js`                                                                                       | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean; cues/splash all assertions passed, engine 40/40, lab smoke ok                                                                                                                                                                                                                                                          |
| end   | c55ed0e+wip | same six gates in README order, plus `go test ./internal/agents/tools -run 'TestSeriesWriteSkippableTool_\|TestNewSeriesWriteSkippableTool_' -v -count=1` and `-race -count=3 -shuffle=on`                                             | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 89.6% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name 41 PASS lines (7 tests, 34 subtests), `-race -count=3 -shuffle=on` ok (seed 1798380912548574003)                                                                                                                                      |
| end   | c55ed0e+wip | same gates in reverse node order (lab, splash, engine, cues, `make qa`, build) plus the acceptance suite again                                                                                                                        | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 89.6% cover; lab smoke ok, splash/cues all assertions passed, engine 40/40; acceptance by name 41 PASS lines, `-race -count=3 -shuffle=on` ok (seed 1798381021420920966)                                                                                                                                                           |

Andon: none.
Surprises:

- `models.ParameterObject` carries no nested `properties`, so the `{itemId, segments:[{startSec, endSec, kind}]}` shape and the names of the six kinds live in the `episodes` array description and the `episodes.items` object description, while `episodes` itself is the one required property and the schema still reports `IsOk`.
- The tool validates each entry (id in the unit, no duplicate, one of the six kinds, finite `0 <= startSec < endSec`) before the single write; the list-level ordering and overlap rule stays with the writer (`skippablewriter.setskippable.2`), whose refusal comes back unchanged with nothing changed, so the rule is not duplicated here.
- An absent `episodes` field clears the whole unit (call.5, `TestSeriesWriteSkippableTool_ClearsAll`), while a present `episodes` that is not an array — `null` included — is refused naming the field (Error management row "`episodes` is not a list").
- `written` counts the episodes the model listed and `cleared` the unit episodes it did not; a listed episode with `segments: []` counts as written.
- The phase-11 test file reuses the package's existing `frameUnit` scan-unit builder rather than a second copy (dupl stayed at 25 clone groups), and `AGENTS.md` gained the `series_write_skippable.go` line under the `tools/` header R9-01 widened.

## Review findings

### Review 14, 2026-12-27

Findings: none.

Verified-good notes:

- Interface block matches `internal/agents/tools/series_write_skippable.go` token-for-token after gofmt (clause doc comments take the same blank-`//` + tab shape phases 9 and 10 use); the file exports only `NewSeriesWriteSkippableTool`, the struct and its three members `Specification`/`Call` stay unexported, and `var _ models.LLMTool = (*seriesWriteSkippableTool)(nil)` holds (compile probe).
- Failure paths traced end to end: `Call` runs `episodesInput` → `episodeWrites` (every entry validated, `seen` map grows only after a valid entry) → one `write` → `encodeWriteCounts`, so any refusal returns `""` with zero `SetSkippable` calls (`writeskippable.call.1`, `call.4`); `write` builds the id list from `unit.Episodes` (never from the model input, so an extra id cannot reach the writer) and `entries` only from accepted writes, so an unlisted episode is cleared by omission (`call.2`, E2, R3); a writer error is returned unchanged before the body is encoded (`call.4`, asserted with `err != failure`); `cleared` is `len(unit.Episodes) - len(writes)`, correct because `writes` is unique and in-unit (`call.3`); the JSON round-trip in `episodesInput`/`segmentsField` normalises int inputs to `float64`, so `secondsField`'s assertion is safe and a `null`/string/object `episodes` or `segments` is refused naming the field (`call.1`, Error management row "`episodes` is not a list"); `episodesInput` returns `nil, nil` only for an absent key, which reaches `SetSkippable` as the empty set (`call.5`).
- Ordering/overlap is deliberately not duplicated here: an unsorted list passes the tool and is refused by the writer before any store change (`skippablewriter.setskippable.2`); the phase Surprise states this and it holds.
- Every clause ID is named by a live subtest: `newwriteskippable.1` (`TestNewSeriesWriteSkippableTool_NilDeps`, 4 cases), `writeskippable.specification.1` (`_Specification`), `writeskippable.call.1` (`_Refusals`, 21 cases), `call.2` (`_WritesSet` 2 cases), `call.3` (`_WritesSet` 1 case), `call.4` (`_WriterError`), `call.5` (`_ClearsAll` 2 cases), `call.6` (`_NoOtherWork` 2 cases). All 7 test-case rows and all 9 acceptance rows ran by name: 41 PASS lines (7 tests, 34 subtests), `-race -count=3 -shuffle=on` ok twice.
- Independent probe (temporary test, removed afterwards; tree clean): the tool wired to the real `storage.Store` refuses an unsorted list with the writer's error and writes nothing, an accepted 2-of-3 write leaves `ep-1` = `[{0 45 recap}]`, `ep-2` = `[]`, `ep-3` = `[]` and returns `{"written":2,"cleared":1}`, and an empty `episodes` clears all three returning `{"written":0,"cleared":3}`.
- Coverage: `series_write_skippable.go` functions 88.9–100% (constructor, `Specification`, `Call`, `episodeWrites`, `episodeWrite`, `write`, kind helpers 100%; `secondsField` 88.9% — the unreachable non-finite arm after the JSON round-trip; `encodeWriteCounts` 75% — the unreachable marshal-error arm); `internal/agents/tools` package 89.6%.
- Gates run twice in one session in two orders, unedited and identical: `go build -o kinoview .` exit 0 twice; `make qa` exit 0 twice (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, none in `series_write_skippable.go`, tools 89.6% both, `internal/series` 92.1% both, `internal/media/storage` 84.0%/84.2%); `node cmd/serve/frontend_test/{cues,engine,splash,lab.smoke}.test.js` exit 0 (engine 40/40) in both passes; `gofumpt -l` reports nothing.
- No earlier phase interface or file weakened: phases 1-10 contract suites pass inside `make qa`; this phase adds only `series_write_skippable.go`, its test file and the `AGENTS.md` `tools/` entry (under the header R9-01 widened); `Removes: None`, `Golden diff: None`.
- Note for future contributors: the closed six-kind set is spelled twice — `skippableKinds`/`isSkippableKind` here and the switch in `internal/media/storage/skippable.go` — so a seventh kind must be added in both places plus `internal/model/skippable.go`; both are closed against the model constants and a probe on every kind passes, so behaviour is right today.