# Phase 9 — Find repeats tool

**Parent:** skipper · **Class:** contract · [README](README.md)

## Goal

The skipper's scan tool: `series_find_repeats` fingerprints the bound scan unit, scans it, and returns its candidates — the tool owns scanning, not the runtime.

## Interface

Written to `internal/agents/tools/series_find_repeats.go`.

```go
package tools

import (
	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesFindRepeatsTool struct {
	unit series.ScanUnit
	fp   series.Fingerprinter
	sc   series.Scanner
}

// NewSeriesFindRepeatsTool returns the tool bound to one scan unit.
//  (newfindrepeats.1) A unit with no episodes, a nil fingerprinter or a nil
//  scanner is an error. (E1)
func NewSeriesFindRepeatsTool(unit series.ScanUnit, fp series.Fingerprinter, sc series.Scanner) (*seriesFindRepeatsTool, error)

// Specification describes the tool to the model.
//  (findrepeats.specification.1) The name is exactly "series_find_repeats" and
//  the input schema takes no properties: the scan is always the bound unit's.
//  (E1)
func (t *seriesFindRepeatsTool) Specification() models.Specification

// Call runs the scan of the bound unit.
//  (findrepeats.call.1) The fingerprinter is asked for every episode of the
//  unit and the scanner is run over the fingerprints that succeeded; the tool
//  returns {"candidates":[…]} holding the scanner's candidates unchanged —
//  support, score and each episode's itemId, startSec and endSec, in the
//  scanner's order. (E6, S3, S4)
//  (findrepeats.call.2) Fewer than two episodes fingerprinted is an error
//  naming how many of how many succeeded, and no candidates. (E6)
//  (findrepeats.call.3) An episode whose fingerprint failed is left out of the
//  scan; two remaining episodes still scan. (E6)
//  (findrepeats.call.4) Any input field is ignored, so an item id outside the
//  unit cannot reach the scan. (E1)
//  (findrepeats.call.5) The tool returns candidates only: it assigns no kind,
//  and it writes no skippable segment. (R6)
//  (findrepeats.call.6) The tool makes no model or network call and returns the
//  same body for the same fingerprints. (R2)
func (t *seriesFindRepeatsTool) Call(input models.Input) (string, error)
```

Consumes: `series.ScanUnit` (phase 1); `series.Fingerprint`, `series.Fingerprinter` (phase 3); `series.Scanner`, `series.Candidate` (phase 4); `models.LLMTool` (`Call`, `Specification`) and `models.Input` / `models.Specification` (clai).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                            | Proof                                     |
| --- | -------------------------------------------------------------------------------- | --------------------------------- | ----------------------------------------- |
| 1   | The tool fingerprints every episode and scans the bound unit                      | findrepeats.call.1, E6            | `TestSeriesFindRepeatsTool_ReturnsCandidates` |
| 2   | The returned candidates are the scanner's, in its order                           | findrepeats.call.1, S3, S4        | `TestSeriesFindRepeatsTool_ReturnsCandidates` |
| 3   | Fewer than two fingerprints is an error naming the counts                         | findrepeats.call.2, E6            | `TestSeriesFindRepeatsTool_FewFingerprints`   |
| 4   | One failed fingerprint is skipped; two successes still scan                        | findrepeats.call.3, E6            | `TestSeriesFindRepeatsTool_SkipsFailedEpisode` |
| 5   | Input fields are ignored and the schema takes none                                | findrepeats.call.4, findrepeats.specification.1, E1 | `TestSeriesFindRepeatsTool_Specification` |
| 6   | The body carries no kind and the tool writes nothing                              | findrepeats.call.5, R6            | `TestSeriesFindRepeatsTool_NoKind`            |
| 7   | Two calls over the same fingerprints return the same body                         | findrepeats.call.6, R2            | `TestSeriesFindRepeatsTool_Deterministic`     |
| 8   | Gates are green at phase start and twice at phase end                             | —                                 | `make qa` and the five gate commands         |

## Test cases

| Test                                              | Level | Proves                            | Given                                                                    | Then                                                                  | Must not                                    |
| ------------------------------------------------- | ----- | --------------------------------- | ------------------------------------------------------------------------ | --------------------------------------------------------------------- | ------------------------------------------- |
| `TestSeriesFindRepeatsTool_ReturnsCandidates`      | unit  | findrepeats.call.1, findrepeats.call.5, E6, S3, S4 | a unit of three episodes, a fake fingerprinter and a fake scanner returning two candidates | one Ensure per episode, one Scan over three fingerprints, the two candidates verbatim | call Scan before the fingerprints exist     |
| `TestSeriesFindRepeatsTool_FewFingerprints`        | unit  | findrepeats.call.2, E6            | three episodes, two fingerprint calls failing                            | an error naming 1 of 3, no JSON body                                   | return an empty candidate list              |
| `TestSeriesFindRepeatsTool_SkipsFailedEpisode`     | unit  | findrepeats.call.3, E6            | three episodes, one fingerprint call failing                             | the scanner receives the two that succeeded                            | fail the whole call                         |
| `TestSeriesFindRepeatsTool_IgnoresInputs`          | unit  | findrepeats.call.4, E1            | an input carrying `{"itemId":"not-in-unit"}`                             | the same body as an empty input                                        | widen the scan beyond the bound unit        |
| `TestSeriesFindRepeatsTool_NoKind`                 | unit  | findrepeats.call.5, R6            | candidates returned                                                      | no `kind` key anywhere in the body                                     | label a candidate                           |
| `TestSeriesFindRepeatsTool_Deterministic`          | unit  | findrepeats.call.6, R2            | the same fingerprints twice                                              | byte-identical bodies                                                  | include a timestamp                         |
| `TestSeriesFindRepeatsTool_Specification`          | unit  | findrepeats.specification.1, E1   | the tool constructed                                                     | name `series_find_repeats`, zero properties, zero required fields      | require a scan-unit or item argument         |
| `TestNewSeriesFindRepeatsTool_NilDeps`             | unit  | newfindrepeats.1                  | a nil fingerprinter, a nil scanner, an empty unit                        | a constructor error per case                                           | panic on Call                               |

## Error management

| Failure                                    | Expected outcome                                                        | Test                                          |
| ------------------------------------------ | ----------------------------------------------------------------------- | --------------------------------------------- |
| Fewer than two episodes fingerprinted      | error naming how many of how many succeeded, no candidates               | `TestSeriesFindRepeatsTool_FewFingerprints`   |
| One episode's fingerprint fails            | that episode is left out, the rest scan                                  | `TestSeriesFindRepeatsTool_SkipsFailedEpisode` |
| nil fingerprinter, nil scanner, empty unit | constructor error                                                        | `TestNewSeriesFindRepeatsTool_NilDeps`        |
| The scan returns no candidates             | body `{"candidates":[]}` and no error                                    | `TestSeriesFindRepeatsTool_ReturnsCandidates` |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

None.

## Implementation notes

| Run   | Commit      | Command                                                                                                                                                                                                                              | Result                                                                                                                                                                                                                                                                                                                                                       |
| ----- | ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| start | c55ed0e     | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` · `node cmd/serve/frontend_test/lab.smoke.js`                                                                                       | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups; cues/splash all assertions passed, engine 40/40, lab smoke ok                                                                                                                                                                                                                           |
| end   | c55ed0e+wip | same as start, plus `go test ./internal/agents/tools -run 'TestSeriesFindRepeatsTool_\|TestNewSeriesFindRepeatsTool_' -v -count=1` and `-race -count=3 -shuffle=on`                                                                    | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 87.6% cover; node cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name 8/8 ok, `-race -count=3 -shuffle=on` ok                                                                                                                        |
| end   | c55ed0e+wip | same gates in reverse node order (lab, splash, engine, cues, build, `make qa`) plus the acceptance suite twice                                                                                                                                 | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups; lab smoke ok, splash/cues all assertions passed, engine 40/40; acceptance by name 8/8 ok, `-race -count=3 -shuffle=on` ok                                                                                                                                                               |
| fix-start | c55ed0e+wip | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/cues.test.js` · `engine.test.js` · `splash.test.js` · `lab.smoke.js`                                                                                                                                                                                                                          | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 87.6% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok                                                                                                                                                                                        |
| fix-end   | c55ed0e+wip | same six gates after widening the `internal/agents/tools/` header in `AGENTS.md:62` to "Concierge and skipper tool implementations (all satisfy clai's LLMTool interface)"                                                                                                                                                                                          | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 87.6% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; no Go or interface change, R9-01 closed                                                                                                                                              |

Andon: none.
Surprises:

- gofmt moves the interface block's `//  (clause)` doc comments on the top-level funcs into a blank `//` line plus a tab-indented block; the file is gofmt-canonical and the clause text stays token-identical, the same shape `internal/series` uses.
- `series.Candidate` / `series.CandidateSegment` already carry the body's JSON tags (`support`, `score`, `segments`; `itemId`, `startSec`, `endSec`), so the tool marshals the scanner's candidates directly through a one-field wrapper and only normalises a nil slice to `[]`.

## Review findings

### Review 9, 2026-12-27

Findings:

- **R9-01** `minor` · check 5 · `AGENTS.md:62`: the `internal/agents/tools/` block header still reads "Concierge tool implementations (all satisfy clai's LLMTool interface)" while this phase added the skipper's `series_find_repeats.go` (line 68) to that directory, so the package map's description of the directory disagrees with what it now holds; behaviour is right and the file entry itself is present and accurate.
  - [x] widen the `tools/` header to cover the skipper's series tools (for example "Concierge and skipper tool implementations (all satisfy clai's LLMTool interface)"), and keep the phase 10/11 entries under the same header.

Verified-good notes:

- Interface block matches `internal/agents/tools/series_find_repeats.go` token-for-token after gofmt (the clause doc comments take the same blank-`//` + tab shape the `internal/series` files use); `seriesFindRepeatsTool` satisfies `models.LLMTool` (`Call`, `Specification`) and exposes no other member.
- Every phase-9 clause ID is named by a live subtest: `newfindrepeats.1` (`TestNewSeriesFindRepeatsTool_NilDeps`, 4 cases), `findrepeats.specification.1` (`TestSeriesFindRepeatsTool_Specification`), `findrepeats.call.1`-`call.6` (`TestSeriesFindRepeatsTool_ReturnsCandidates`, `_FewFingerprints`, `_SkipsFailedEpisode`, `_IgnoresInputs`, `_NoKind`, `_Deterministic`); all 8 acceptance tests by name pass, `-race -count=3 -shuffle=on` passes twice.
- Failure paths traced: `fingerprints` asks `Ensure` for every episode in unit order and drops only the failed ones (`findrepeats.call.3`); a scan needs `minRepeatEpisodes == 2` successes before `Scan` is called, so the error path (`findrepeats.call.2`) returns `""` and never scans (`TestSeriesFindRepeatsTool_FewFingerprints` asserts `sc.calls == 0`); `encodeCandidates` normalises a nil candidate slice to `[]` so an empty scan is `{"candidates":[]}` and never `null`; `_ = input` keeps every input field out of the scan (`findrepeats.call.4`).
- The tool holds no writer, renderer or model dependency, so `findrepeats.call.5` / R6 hold structurally; `series.Candidate` / `series.CandidateSegment` JSON tags already carry `support`, `score`, `segments`, `itemId`, `startSec`, `endSec`, so candidates pass through unchanged and in scanner order (S3, S4).
- No earlier phase interface was touched: `internal/series/{identity,fingerprint,scan}.go` still match the phase 1/3/4 interface blocks; phase 9 adds only `internal/agents/tools/series_find_repeats.go`, its test file and the AGENTS.md entry. `Removes: None` and `Golden diff: None` hold.
- `series_find_repeats.go` statement coverage: constructor, `Specification`, `Call` and `fingerprints` 100%; `encodeCandidates` 83.3% (the unreachable `json.Marshal` error arm) - `internal/agents/tools` package 87.6%.
- Gates run twice in one session in two different orders, unedited and identical: `go build -o kinoview .`, `make qa`, `node cmd/serve/frontend_test/{cues,engine,splash}.test.js`, `node cmd/serve/frontend_test/lab.smoke.js` all exit 0.
