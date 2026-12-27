# Phase 5 — Frame renderer

**Parent:** series · **Class:** contract · [README](README.md)

## Goal

Render 480 px JPEG stills at the times the skipper nominates, in request order, in memory, with no files and no partial results.

## Interface

Written to `internal/series/frames.go`.

```go
package series

import "context"

// FrameRequest asks for one still: the episode it belongs to and an absolute
// media time.
type FrameRequest struct {
	ItemID string  `json:"itemId"`
	Path   string  `json:"path"`
	AtSec  float64 `json:"atSec"`
}

// Still is one rendered still.
type Still struct {
	ItemID string  `json:"itemId"`
	AtSec  float64 `json:"atSec"`
	JPEG   []byte  `json:"-"`
}

// FrameRenderer renders stills at nominated times. (S5)
type FrameRenderer interface {
	// Render returns one still per request, in request order.
	//  (framerenderer.render.1) Every returned frame is a JPEG FrameWidth pixels
	//  wide, produced by a local ffmpeg scale to FrameWidth; no file is written
	//  anywhere: the bytes come back in memory. (S5)
	//  (framerenderer.render.2) The result holds exactly one frame per request,
	//  in request order, each carrying its request's ItemID and AtSec. (S5)
	//  (framerenderer.render.3) More than MaxFramesPerRender requests are
	//  refused with an error and no frames. (S5)
	//  (framerenderer.render.4) A failure of any one frame returns an error and
	//  no frames: there are no partial results. (S5)
	//  (framerenderer.render.5) The command seeks to AtSec, so the still is the
	//  frame at the requested time and not the file's first frame. (R7)
	//  (framerenderer.render.6) Rendering is local and deterministic: no network
	//  or model call happens and equal requests return equal bytes. (R2, R7)
	Render(ctx context.Context, requests []FrameRequest) ([]Still, error)
}

// NewFrameRenderer returns a FrameRenderer that renders through runner and
// scales to params.FrameWidth, refusing more than params.MaxFramesPerRender
// requests.
//  (newframerenderer.1) A nil runner is an error. (S5)
func NewFrameRenderer(runner CommandRunner, params Params) (FrameRenderer, error)
```

Consumes: `series.CommandRunner` (phase 2); `series.Params` (phase 1).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                              | Proof                                  |
| --- | -------------------------------------------------------------------------------- | ----------------------------------- | -------------------------------------- |
| 1   | One 480 px wide JPEG per request, in request order                                 | framerenderer.render.1, framerenderer.render.2, S5 | `TestFrameRendererContract_Order` |
| 2   | No file is written by a render                                                     | framerenderer.render.1, S5          | `TestFrameRendererContract_NoFiles`     |
| 3   | Seven requests with a limit of six are refused and render nothing                   | framerenderer.render.3              | `TestFrameRendererContract_TooMany`     |
| 4   | A failure on the third frame returns no frames at all                              | framerenderer.render.4, S5          | `TestFrameRendererContract_PartialFailure` |
| 5   | The still is taken at the requested time                                           | framerenderer.render.5, R7          | `TestFrameRendererContract_SeekArgs`    |
| 6   | Equal requests return equal bytes                                                  | framerenderer.render.6, R2          | `TestFrameRendererContract_Deterministic` |
| 7   | Gates are green at phase start and twice at phase end                             | —                                   | `make qa` and the five gate commands    |

## Test cases

| Test                                      | Level          | Proves                                   | Given                                                     | Then                                                              | Must not                                  |
| ----------------------------------------- | -------------- | ---------------------------------------- | --------------------------------------------------------- | ------------------------------------------------------------------ | ----------------------------------------- |
| `TestFrameRendererContract_Order`          | contract suite | framerenderer.render.1, framerenderer.render.2 | four requests whose fake renders return four distinct JPEGs | frames in request order with the matching ItemID and AtSec         | reorder by item id or by time             |
| `TestFrameRendererContract_Width`          | contract suite | framerenderer.render.1                   | FrameWidth 480, then 240                                  | the ffmpeg args carry `scale=480:-1`, then `scale=240:-1`           | hard-code 480 or keep the source size     |
| `TestFrameRendererContract_NoFiles`        | contract suite | framerenderer.render.1, S5               | a render in a temp working directory                     | the directory is empty afterwards and no output path is in the args | write a temp png or jpeg                  |
| `TestFrameRendererContract_TooMany`        | contract suite | framerenderer.render.3                   | seven requests                                           | an error naming the limit and nil frames                            | truncate to six and render those          |
| `TestFrameRendererContract_PartialFailure` | contract suite | framerenderer.render.4, S5               | a runner failing the third of four renders               | an error and nil frames                                             | return the two frames already rendered    |
| `TestFrameRendererContract_SeekArgs`       | contract suite | framerenderer.render.5, R7               | a request at 230.5 s                                     | the ffmpeg args seek to 230.5 s before the input                    | render the first frame                    |
| `TestFrameRendererContract_JPEGMagic`      | contract suite | framerenderer.render.1                   | a fake returning a minimal real JPEG                     | the frame decodes as image/jpeg                                      | accept arbitrary bytes                    |
| `TestFrameRendererContract_Deterministic`  | contract suite | framerenderer.render.6, R2               | the same request rendered twice                          | byte-identical frames                                                | include a timestamp in the bytes          |
| `TestNewFrameRenderer_NilRunner`           | unit           | newframerenderer.1                       | nil runner                                               | constructor error                                                    | panic on first Render                     |

## Error management

| Failure                              | Expected outcome                                    | Test                                       |
| ------------------------------------ | --------------------------------------------------- | ------------------------------------------ |
| More than `MaxFramesPerRender` asked | error naming the limit, nil frames                  | `TestFrameRendererContract_TooMany`        |
| One ffmpeg render fails              | error, nil frames                                   | `TestFrameRendererContract_PartialFailure` |
| The render returns bytes that are not a JPEG | error naming the request, nil frames        | `TestFrameRendererContract_JPEGMagic`      |
| ctx cancelled mid-render             | error wrapping the context's, the child killed      | `TestFrameRendererContract_PartialFailure` |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Scan calibration record for one real season (certifies series)   | After the gates are green: one rendered frame of a real candidate is looked at by a person, because the automated suite drives rendering through a fake runner. | Phase 2 to 5 green on `make qa`.                       | Human runs the scan calibration of the README Validation policy and confirms the rendered frames show the candidate content; any parameter change needs a README amendment and sign-off. |

## Implementation notes

| Event | Date       | Actor | Gates                                                          | Result   |
| ----- | ---------- | ----- | -------------------------------------------------------------- | -------- |
| start | 2026-12-27 | work  | `go build -o kinoview .` | exit 0 |
| start | 2026-12-27 | work  | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| start | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 engine tests passed |
| start | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `go build -o kinoview .` (pass 1) | exit 0 |
| end | 2026-12-27 | work  | `make qa` (pass 1) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 92.1% cover |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` (pass 1) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` (pass 1) | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2) | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` (pass 2) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `make qa` (pass 2) | exit 1: `internal/media` `TestEventStream_ReassemblesFragmentedFrames` `TempDir RemoveAll cleanup: directory not empty` (quality andon A03; superseded by the pass 2 rerun below after the A03 fix) |
| end | 2026-12-27 | work  | `go build -o kinoview .` (pass 2) | exit 0 |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestFrameRendererContract_\|TestNewFrameRenderer_' -v -count=1` | exit 0, 9/9 contract and unit tests by name |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestFrameRenderer\|TestNewFrameRenderer' -race -count=3 -shuffle=on -timeout=120s` | exit 0 |
| fix-start | 2026-12-27 | fix | `go build -o kinoview .` | exit 0 |
| fix-end | 2026-12-27 | fix | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| fix-end | 2026-12-27 | fix | `node cmd/serve/frontend_test/cues.test.js`, `engine.test.js` (40/40), `splash.test.js`, `lab.smoke.js` | exit 0 |
| end | 2026-12-27 | work  | `go build -o kinoview .` (pass 2 rerun after A03 fix) | exit 0 |
| end | 2026-12-27 | work  | `make qa` (pass 2 rerun after A03 fix) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 92.1% cover |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` (pass 2 rerun) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` (pass 2 rerun) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` (pass 2 rerun) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2 rerun) | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestFrameRendererContract_\|TestNewFrameRenderer_' -v -count=1` (pass 2 rerun) | exit 0, 9/9 contract and unit tests by name |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestFrameRenderer\|TestNewFrameRenderer' -race -count=3 -shuffle=on -timeout=120s` (pass 2 rerun) | exit 0 |

Andon: none open. A03 (quality andon, end pass 2 `make qa`): `internal/media` `TestEventStream_ReassemblesFragmentedFrames` failed its `t.TempDir()` cleanup with `unlinkat .../001: directory not empty`. `Indexer.Close` returns without awaiting the `go i.runCascade` goroutine a websocket disconnect triggers, so the butler cascade still writes `suggestions.json` into the test's suggestions directory while the cleanup removes it. `internal/media` is untouched by phase 5; end pass 1 was green and the flake did not reproduce in three isolated `go test ./internal/media -race -count=3 -timeout=30s` runs nor in ten `-run TestEventStream` runs. Filed as A03 with owner fix, closed by fix; the pass 2 rerun above is green.

Surprises:

- `internal/series/frames.go` holds the Interface block verbatim plus the unexported renderer; the contract suite is `frames_contract_test.go` (eight `TestFrameRendererContract_` tests; `_NoFiles` runs without `t.Parallel` because it `t.Chdir`s into a temp directory) and `TestNewFrameRenderer_NilRunner` is in `frames_test.go`. No phase 1-4 file changed: the renderer consumes only `series.CommandRunner` and `series.Params`.
- The renderer runs plain `ffmpeg` through `CommandRunner.Output` (the phase clauses name a local ffmpeg, no `nice` wrapper) with `-ss <AtSec>` before `-i <path>`, `-vf scale=<FrameWidth>:-1`, `-frames:v 1`, `-f mjpeg -`, so the JPEG comes back on stdout and no file is written; every still is checked with `jpeg.DecodeConfig` to be a JPEG exactly `FrameWidth` pixels wide and every failure error names the request's ItemID, path and time.
- `AGENTS.md` Package Map: `frames.go` added to the `internal/series` block and the package comment widened to the frame renderer; no other package changed.

## Review findings

None.
### Review 5, 2026-12-27

Findings: none.

Verified-good notes:

- Round 5: the only prior finding on this node is A03 (quality andon, closed by fix). Verified resolved: `internal/media/index_eventstream_test.go` now waits for the disconnect cascade's suggestion write (`testboil.CheckTrueWithinTimeout`; `Manager.Add` appends and saves under the same mutex, so a non-empty `Get()` proves the `suggestions.json` write returned before `t.TempDir()` cleanup), the classify early `ctx.Err()` guard makes the cancelled-context return deterministic, and `go test ./internal/media -run TestEventStream -race -count=10 -timeout=180s` is green.
- The interface block in `internal/series/frames.go` matches the phase `Interface` block token-for-token after gofmt comment normalisation; the file exports only `FrameRequest`, `Still`, `FrameRenderer` and `NewFrameRenderer`, and the renderer consumes only `CommandRunner.Output` and `Params`.
- Clauses traced through every branch: `Render` checks the limit once before any child starts (`checkLimit` uses `>`, so exactly `MaxFramesPerRender` renders are allowed); `renderOne` checks `ctx.Err()` before spawning and re-wraps `ctx.Err()` when the child failed because of the cancellation; `checkJPEG` proves the bytes decode as a JPEG exactly `FrameWidth` px wide. Every error path returns `nil` frames, so `framerenderer.render.3`/`.4` hold with no partial result and no leaked child (`exec.CommandContext` kills it, phase 2).
- `renderArgs` is a pure function of the request and params (`-ss <AtSec>` before `-i`, `scale=<FrameWidth>:-1`, `-frames:v 1 -f mjpeg -`), so `framerenderer.render.6` determinism and the no-file property follow from the args; `formatSeconds` is `strconv.FormatFloat(…, -1, 64)`, so 230.5 renders as `230.5` and `-ss` lands before the input.
- Real-ffmpeg cross-check of the exact argv (`-nostdin -hide_banner -loglevel error -ss T -i path -frames:v 1 -vf scale=480:-1 -f mjpeg -`): a 480 px wide JPEG on stdout for 320x203, 300x201, 640x361, 1280x721, 1920x1081, 720x404 and 1920x1080 sources (odd scaled heights encode fine on ffmpeg 8.0.1) and distinct bytes at `-ss 0`, `-ss 2` and `-ss 7.5`, so `scale=…:-1` and the input-side `-ss` are sound against the real child, not only the fake.
- Zero `Params` degrades without a panic (limit 0 refuses any request; an empty render returns no stills), the same posture as the phase 3/4 `ZeroParams` tests, though no test names it; `checkJPEG`'s `width > 0` guard is what lets a zero `FrameWidth` skip the width proof, and a real ffmpeg rejects `scale=0:-1` first, so no wrongly sized still can be accepted.
- Every clause ID, acceptance row and error-management row is exercised by a named subtest: `framerenderer.render.1` (width, no-files, jpeg-magic), `.2` (order, zero requests), `.3` (too many), `.4` (partial failure, ctx cancelled mid-render, pre-cancelled ctx), `.5` (seek args), `.6` (deterministic), `newframerenderer.1` (nil runner). `frames.go` is at 100% statement coverage; the package is 92.1%.
- No phase 1-4 interface or file weakened: the phase touched `internal/series/frames.go`, `frames_contract_test.go`, `frames_test.go` and the `AGENTS.md` Package Map (plus the A03 andon pair), no golden changed, dupl clone groups stay at 25, and every phase 1-4 contract suite passes in `make qa`.
