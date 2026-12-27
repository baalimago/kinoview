# Phase 10 — Render frames tool

**Parent:** skipper · **Class:** contract · [README](README.md)

## Goal

The skipper's eye: `series_render_frames` renders 480 px JPEG stills at the times the model nominates and hands them back as images it can see, refusing anything outside the bound scan unit.

## Interface

Written to `internal/agents/tools/series_render_frames.go`.

```go
package tools

import (
	"context"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesRenderFramesTool struct {
	unit   series.ScanUnit
	render series.FrameRenderer
}

// NewSeriesRenderFramesTool returns the tool bound to one scan unit.
//  (newrenderframes.1) A unit with no episodes or a nil renderer is an error.
//  (E1)
func NewSeriesRenderFramesTool(unit series.ScanUnit, render series.FrameRenderer) (*seriesRenderFramesTool, error)

// Specification describes the tool to the model.
//  (renderframes.specification.1) The name is exactly "series_render_frames";
//  the input is an object with one required array `frames` of
//  {itemId, atSec}, at most MaxFramesPerRender entries. (E1, S5)
func (t *seriesRenderFramesTool) Specification() models.Specification

// CallParts renders the requested stills and returns them as message parts.
//  (renderframes.callparts.1) Every entry of input.frames names an episode of
//  the bound unit and a finite atSec >= 0; an item id outside the unit, a
//  missing or non-numeric time, an empty list or more than MaxFramesPerRender
//  entries is refused with an error and no parts. (E1, S5)
//  (renderframes.callparts.2) The stills are rendered through the
//  FrameRenderer in one call, in request order; the result is one text part
//  naming the item id and time, then one image part per frame in the same
//  order, each carrying the JPEG bytes the renderer returned. (S5, R7)
//  (renderframes.callparts.3) The tool writes no file and returns no other
//  content: rendered stills are the skipper's only video evidence. (S5, R7)
//  (renderframes.callparts.4) Call returns the described text of the same
//  parts, so a text-only model still learns what was rendered. (S5)
func (t *seriesRenderFramesTool) CallParts(ctx context.Context, input models.Input) ([]models.Part, error)
func (t *seriesRenderFramesTool) Call(input models.Input) (string, error)
```

Consumes: `series.ScanUnit`, `series.Params` (phase 1); `series.FrameRequest`, `series.Still`, `series.FrameRenderer` (phase 5); `models.PartsCaller` (`Call`, `CallParts`, `Specification`), `models.Input`, `models.Part`, `models.ImagePart`, `models.TextPart` (clai).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                            | Proof                                     |
| --- | -------------------------------------------------------------------------------- | --------------------------------- | ----------------------------------------- |
| 1   | One image part per requested frame, in request order                               | renderframes.callparts.2, S5      | `TestSeriesRenderFramesTool_Order`            |
| 2   | Every image part carries the renderer's JPEG bytes with MIME `image/jpeg`          | renderframes.callparts.2, R7      | `TestSeriesRenderFramesTool_Order`            |
| 3   | An item id outside the bound unit is refused and nothing is rendered               | renderframes.callparts.1, E1      | `TestSeriesRenderFramesTool_Refusals`         |
| 4   | An empty list, a bad time and more than six frames are refused                     | renderframes.callparts.1, S5      | `TestSeriesRenderFramesTool_Refusals`         |
| 5   | A renderer failure returns an error and no parts                                   | renderframes.callparts.1, S5      | `TestSeriesRenderFramesTool_RendererFailure`  |
| 6   | No file is written and no other evidence is returned                               | renderframes.callparts.3, R7      | `TestSeriesRenderFramesTool_NoOtherContent`   |
| 7   | `Call` returns the described text of the same parts                                | renderframes.callparts.4, S5      | `TestSeriesRenderFramesTool_Call`             |
| 8   | The schema names the tool and requires the `frames` array                          | renderframes.specification.1, E1  | `TestSeriesRenderFramesTool_Specification`    |
| 9   | Gates are green at phase start and twice at phase end                             | —                                 | `make qa` and the five gate commands          |

## Test cases

| Test                                            | Level | Proves                          | Given                                                                | Then                                                                          | Must not                                     |
| ----------------------------------------------- | ----- | ------------------------------- | -------------------------------------------------------------------- | ------------------------------------------------------------------------------ | -------------------------------------------- |
| `TestSeriesRenderFramesTool_Order`              | unit  | renderframes.callparts.2, S5, R7 | a unit of two episodes, three frame requests, a fake renderer returning three JPEGs | one renderer call with the three requests in order; text part then three image parts in the same order | reorder, merge or drop a frame               |
| `TestSeriesRenderFramesTool_Refusals`           | unit  | renderframes.callparts.1, E1, S5 | one case each: id outside the unit, empty frames, `atSec` missing, `atSec` negative, seven frames | an error per case and zero renderer calls                                      | render the valid subset                      |
| `TestSeriesRenderFramesTool_PathBinding`        | unit  | renderframes.callparts.1, E1    | a request naming an episode of the unit by id                          | the renderer receives that episode's path, not an id-derived path               | accept a path from the model                 |
| `TestSeriesRenderFramesTool_RendererFailure`    | unit  | renderframes.callparts.1, S5    | a renderer returning an error                                          | an error and nil parts                                                         | emit the text part alone                     |
| `TestSeriesRenderFramesTool_NoOtherContent`     | unit  | renderframes.callparts.3, R7    | a successful render in a temp working directory                        | only the text and image parts; the directory is still empty                     | write the JPEGs to disk                      |
| `TestSeriesRenderFramesTool_Call`               | unit  | renderframes.callparts.4, S5    | the same request through `Call`                                        | the described text of the same parts                                            | return raw bytes as text                     |
| `TestSeriesRenderFramesTool_Specification`      | unit  | renderframes.specification.1, E1 | the constructed tool                                                  | name `series_render_frames`, required `frames`, `itemId` and `atSec` described   | leave the time optional or undocumented      |
| `TestNewSeriesRenderFramesTool_NilDeps`         | unit  | newrenderframes.1               | a nil renderer and an empty unit                                       | a constructor error per case                                                    | panic on CallParts                           |

## Error management

| Failure                                            | Expected outcome                                                     | Test                                          |
| -------------------------------------------------- | -------------------------------------------------------------------- | --------------------------------------------- |
| Item id outside the bound unit                     | error naming the id, no render, no parts                             | `TestSeriesRenderFramesTool_Refusals`         |
| More than `MaxFramesPerRender` frames asked        | error naming the limit, no render                                    | `TestSeriesRenderFramesTool_Refusals`         |
| `frames` empty or missing                          | error naming the field, no render                                    | `TestSeriesRenderFramesTool_Refusals`         |
| `atSec` missing, non-numeric or negative           | error naming the entry, no render                                    | `TestSeriesRenderFramesTool_Refusals`         |
| The renderer fails                                 | error returned unchanged, nil parts                                  | `TestSeriesRenderFramesTool_RendererFailure`  |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

None.

## Implementation notes

| Run   | Commit      | Command                                                                                                                                                                          | Result                                                                                                                                                                                                                                                                                    |
| ----- | ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| start | c55ed0e     | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` · `node cmd/serve/frontend_test/lab.smoke.js`                                   | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups; cues/splash all assertions passed, engine 40/40, lab smoke ok                                                                                                                                                        |
| end   | c55ed0e+wip | same six gates, plus `go test ./internal/agents/tools -run 'TestSeriesRenderFramesTool_\|TestNewSeriesRenderFramesTool_' -v -count=1` and `-race -count=3 -shuffle=on`           | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 88.6% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name 8/8 ok, `-race -count=3 -shuffle=on` ok (seed 1798380505040957462)                              |
| end   | c55ed0e+wip | same gates in reverse node order (lab, splash, engine, cues, `make qa`, build) plus the acceptance suite again                                                                    | all exit 0: build ok; `make qa` 24 packages ok, 25 dupl clone groups, internal/agents/tools 88.6% cover; lab smoke ok, splash/cues all assertions passed, engine 40/40; acceptance by name 8/8 ok, `-race -count=3 -shuffle=on` ok                                                         |

Andon: none.
Surprises:

- `models.ParameterObject` has no nested `properties`, so the `{itemId, atSec}` entry shape is documented in the `frames` and `frames.items` descriptions (both fields named and marked required; the schema still reports `IsOk`).
- The tool is constructed without `series.Params`, so the 6-frame ceiling is `series.DefaultParams().MaxFramesPerRender`; the limit is validated before the renderer is called and the error names both the count and the limit.
- `Call` joins each part's `Describe()` (the clai `PartsCaller` contract), so a pending image reads `[image <handle>]` and the raw JPEG bytes never reach the text.
- `frames` is JSON-round-tripped before the per-entry checks so the tool sees the JSON the model sent (float64 times, explicit key presence) whatever Go types a caller passes through `models.Input`.

## Review findings

### Review 13, 2026-12-27

Findings: none.

Verified-good notes:

- Interface block matches `internal/agents/tools/series_render_frames.go` token-for-token after gofmt (the clause doc comments take the same blank-`//` + tab shape phase 9 uses); the file exports only `NewSeriesRenderFramesTool` and the three methods `Specification`, `CallParts`, `Call`, and the type satisfies `models.PartsCaller` and `models.LLMTool` (compile probe).
- Clauses traced through every branch: `frameRequests` validates every entry before the single `render.Render` call, so a refused entry (even the last of a mixed list) leaves zero renderer calls (`renderframes.callparts.1`); the limit check is `>` so exactly `MaxFramesPerRender` (6) renders and 7 is refused naming count and limit; `framesInput` JSON-round-trips `frames`, so int/float times normalise to `float64` and an explicit `atSec` key is required — NaN/Inf are refused at `json.Marshal`, so `atSecField`'s finite check is defence-in-depth and unreachable through the JSON path; the item id is matched to a unit episode by exact id and `Path` always comes from the unit (a model-supplied `path` is ignored, `_PathBinding`); a renderer error is returned unchanged with nil parts; `Call` joins `Describe()` with `"\n"` and returns `CallParts`' error unchanged (clai `PartsCaller` 2/3), so pending images read `[image <handle>]` and raw JPEG bytes never reach the text.
- Every clause ID is named by a live subtest: `newrenderframes.1` (`TestNewSeriesRenderFramesTool_NilDeps`, 3 cases), `renderframes.specification.1` (`_Specification`), `renderframes.callparts.1` (`_Refusals` 9 cases, `_PathBinding`, `_RendererFailure`), `renderframes.callparts.2` (`_Order` 2 cases), `renderframes.callparts.3` (`_NoOtherContent`), `renderframes.callparts.4` (`_Call`). All 8 acceptance tests by name pass; edge probes (frames `null`, frames as object, non-object entries, `atSec` null/bool/int, numeric `itemId`, mixed valid+invalid, exactly six) all answered per clause with zero partial renders.
- `Specification`: clai v1.13.0's `models.ParameterObject` carries no nested `Properties`/`Required`, so the `{itemId, atSec}` entry shape lives in the `frames` and `frames.items` descriptions (both fields named, both marked required) while `frames` itself is in `Required` and `InputSchema.IsOk()` holds — the phase Surprise is accurate.
- Coverage: `series_render_frames.go` functions 90.9–100% (`framesInput` 91.7% — the unreachable `json.Marshal` error arm; `atSecField` 90.9% — the unreachable finite check); `internal/agents/tools` package 88.6%.
- Gates run twice in one session in two orders, unedited and identical (no file modified — `gofumpt -w` left the tree byte-identical): `go build -o kinoview .` exit 0 twice; `make qa` exit 0 twice (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, none in `series_render_frames.go`); `node cmd/serve/frontend_test/{cues,engine,splash,lab.smoke}.test.js` exit 0 (engine 40/40) in both passes.
- No earlier phase interface or file weakened: the phases 1-9 contract suites pass inside `make qa`; `Removes: None` and `Golden diff: None` hold; `AGENTS.md` carries the `series_render_frames.go` entry under the header R9-01 widened.
- Caveat for phase 13, not a finding: the ceiling is `series.DefaultParams().MaxFramesPerRender` because the signed constructor takes no `series.Params`; a runtime that wires a renderer with a smaller `MaxFramesPerRender` gets the renderer's refusal (error, no parts) rather than the tool's own limit error, so the runtime should keep the renderer at the default.