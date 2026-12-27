# Phase 13 — Skipper runtime and wiring

**Parent:** skipper · **Class:** composition · [README](README.md)

## Goal

The skipper tick and its serve wiring: at most one eligible scan unit per tick after a persisted cursor, fingerprints first, the skipper run under a timeout, and the cursor and digests persisted — with every real child wired in.

## Interface

Written to `internal/agents/skipper/runtime.go` (package `skipper`, beside the factory of phase 12), wired from `cmd/serve/serve.go` (flags) and `cmd/serve/serve_setup.go` (children).

```go
package skipper

import (
	"context"
	"time"

	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/series"
)

// Runtime owns the skipper tick.
type Runtime interface {
	// Tick examines at most one eligible scan unit and reports which, if any.
	//  (runtime.tick.1) The units are the scan units of the item snapshot, one
	//  per show season, taken from series.Group — the grouping the shows page
	//  serves. A unit is eligible when it holds at least MinEpisodes episodes
	//  and its digest differs from the persisted one. At most one unit is
	//  examined per tick: the first eligible unit after the persisted cursor in
	//  unit order, wrapping to the first when none follows. (E3, R1, R8, S1, S7)
	//  (runtime.tick.2) Fingerprints are ensured for every episode of the unit
	//  before the skipper runs; when fewer than MinEpisodes succeed the skipper is
	//  skipped and the unit's digest is not persisted. (E6, S2)
	//  (runtime.tick.3) The skipper run is bounded by the configured timeout; the
	//  digest and the cursor are persisted only after the run returned nil.
	//  (E4, E3)
	//  (runtime.tick.4) A unit whose run failed stays eligible and the cursor
	//  still moves past it, so unit order is not starved. (E3)
	//  (runtime.tick.5) A unit whose digest equals the persisted digest causes no
	//  skipper run and no model call. (E3)
	//  (runtime.tick.6) The runtime does not scan, render or write: those belong
	//  to the three tools. (E6)
	//  (runtime.tick.7) When the state cannot be persisted after an accepted
	//  write, the annotations stay in place, the digest is not recorded, and the
	//  next tick retries the same unit. (E4)
	Tick(ctx context.Context) (series.ScanUnit, bool, error)

	// Run waits the startup delay, then ticks every interval until ctx is done.
	//  (runtime.run.1) Ticks never overlap; a tick's own timeout applies to its
	//  skipper run, and cancelling ctx stops the loop. (E3)
	Run(ctx context.Context)
}

// runtime is the Runtime implementation; New fills it from the options, and its
// fields belong to the package.
type runtime struct{}

// RuntimeOption configures New.
type RuntimeOption func(*runtime)

// WithInterval sets the tick interval (README: 1h).
//  (runtime.withinterval.1) A zero interval is refused by New. (E3)
func WithInterval(d time.Duration) RuntimeOption

// WithTimeout sets the per-run timeout (README: 10m).
//  (runtime.withtimeout.1) A zero timeout is refused by New. (E4)
func WithTimeout(d time.Duration) RuntimeOption

// WithStartupDelay sets the delay before the first tick (README: 1m).
//  (runtime.withstartupdelay.1) Run waits this long before its first tick; zero
//  ticks at once. (E3)
func WithStartupDelay(d time.Duration) RuntimeOption

// WithStatePath sets the state file (README: <configDir>/skipper/state.json).
//  (runtime.withstatepath.1) An empty path is refused by New. (E3, E4)
func WithStatePath(path string) RuntimeOption

// WithItems sets the item snapshot source.
//  (runtime.withitems.1) Every tick reads the units from this source; a nil
//  lister is refused by New. (E3)
func WithItems(lister agents.ItemLister) RuntimeOption

// WithGroup sets the series definition: one unit per show season.
//  (runtime.withgroup.1) The units of every tick come from this Group, the same
//  grouping the shows page serves; a nil group is refused by New. (R1, R8, S1)
func WithGroup(g series.Group) RuntimeOption

// WithFingerprinter sets the fingerprinter the runtime ensures before a run.
//  (runtime.withfingerprinter.1) A nil fingerprinter is refused by New. (E6)
func WithFingerprinter(fp series.Fingerprinter) RuntimeOption

// WithSkipperFactory sets the factory the runtime binds one skipper with.
//  (runtime.withskipperfactory.1) A nil factory is refused by New. (E1)
func WithSkipperFactory(f agents.SkipperFactory) RuntimeOption

// WithParams sets the series parameters the digest is computed over.
//  (runtime.withparams.1) The digest of a unit is computed over exactly these
//  parameters; without the option it uses series.DefaultParams(). (S7)
func WithParams(p series.Params) RuntimeOption

// WithSkipperVersion sets the skipper version the digest is computed over
// (README: SkipperVersion 1).
//  (runtime.withskipperversion.1) A zero version is refused by New. (S7)
func WithSkipperVersion(v int) RuntimeOption

// New returns the Runtime.
//  (newruntime.1) An empty state path, a nil item lister, group, fingerprinter
//  or skipper factory, a zero interval, a zero timeout or a zero skipper version
//  is an error: without them no runtime exists. (E5)
func New(opts ...RuntimeOption) (Runtime, error)
```

- `runtime.statefile.1` — The state file at the state path holds the cursor unit key and a map of unit key to digest, and is written through a temporary file and a rename; a missing or unreadable state file is an empty state, not an error. (E3, E4)

The wiring: `-skipper` (default `""`, off), `-skipperInterval` (default 1h) and `-skipperTimeout` (default 10m); the startup delay is 1m and the state path is `<configDir>/skipper/state.json`. `serve` builds the real children — `series.NewGroup()`, `series.NewExtractor(params)`, `series.NewFingerprinter(ext, params, cacheDir)`, `series.NewScanner(params)`, `series.NewFrameRenderer(runner, params)`, `skipper.NewFactory(WithModel(…), WithConfigDir(…), WithSeries(…), WithWriter(store))` — and then `skipper.New(...)`; with no model flag `NewFactory` refuses, so serve builds no factory, no runtime and no goroutine.

Consumes: `agents.ItemLister` (repository); `series.Group`, `series.Params`, `series.Digest`, `series.ScanUnit` (phase 1); `series.Fingerprinter` (phase 3); `series.NewGroup`, `series.NewExtractor`, `series.NewFingerprinter`, `series.NewScanner`, `series.NewFrameRenderer` (phases 1 to 5, the children serve builds); `agents.SkipperFactory`, `skipper.NewFactory`, `WithModel`, `WithConfigDir`, `WithSeries`, `WithWriter` (phase 12); `agents.SkippableWriter` (phase 6); `cmd/serve` flag surface (repository).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                                  | Proof                                          |
| --- | -------------------------------------------------------------------------------- | --------------------------------------- | ---------------------------------------------- |
| 1   | One tick examines at most one eligible unit, the next after the cursor, wrapping | runtime.tick.1, E3, R1, R8, S1          | `TestRuntime_CursorWraps`                       |
| 2   | An unchanged digest costs zero skipper runs and zero model calls                    | runtime.tick.5, E3                      | `TestRuntime_SecondTickSkips`                   |
| 3   | Fewer than two fingerprints skips the skipper and records no digest                 | runtime.tick.2, E6, S2                  | `TestRuntime_FewFingerprintsSkip`               |
| 4   | A failed run leaves digest and annotations unchanged and does not starve later units | runtime.tick.3, runtime.tick.4, E4     | `TestRuntime_FailedUnitDoesNotStarve`           |
| 5   | A state write failure after an accepted write retries the unit next tick            | runtime.tick.7, runtime.statefile.1, E4 | `TestRuntime_StateWriteFailureRetries`          |
| 6   | The runtime scans, renders and writes nothing itself                                | runtime.tick.6, E6                      | `TestRuntime_NoScanOrWrite`                     |
| 7   | A tick's skipper run is bounded by the timeout                                       | runtime.tick.3                          | `TestRuntime_Timeout`                           |
| 8   | With no model flag there is no factory, no runtime, no goroutine and no model call  | newruntime.1, newfactory.1, E5          | `TestServe_SkipperFlagOffNoRuntime`              |
| 9   | The skip route answers with the skipper off and on                                   | E5                                      | `TestServe_SkipRouteMountedEitherWay`           |
| 10  | The three flags exist with their defaults                                           | —                                       | `TestServe_SkipperFlagsRegistered`               |
| 11  | Wired end to end, a tick's accepted write is served by the skip route                | E2, K2, R4                              | `TestRuntime_AcceptedWriteIsServed`             |
| 12  | Gates are green at phase start and twice at phase end                             | —                                       | `make qa` and the five gate commands            |

## Test cases

| Test                                      | Level                  | Proves                                   | Given                                                                                 | Then                                                                                 | Must not                                     |
| ----------------------------------------- | ---------------------- | ---------------------------------------- | ------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ | -------------------------------------------- |
| `TestRuntime_CursorWraps`                 | integration scenario   | runtime.tick.1, E3, R1, R8, S1            | one snapshot with three eligible seasons of two shows                                  | ticks 1, 2, 3 examine the three units in unit order and tick 4 returns to the first   | examine two units in one tick                |
| `TestRuntime_SecondTickSkips`             | integration scenario   | runtime.tick.5, E3                        | one eligible unit and a scripted skipper that writes a set                              | tick 1 writes; tick 2 runs no skipper and makes no model call                          | re-run because the cursor moved              |
| `TestRuntime_FewFingerprintsSkip`         | integration scenario   | runtime.tick.2, E6, S2                    | two episodes, the extractor failing one                                                | the skipper is not bound, no digest is recorded, the tick reports the unit examined    | mark the digest done                        |
| `TestRuntime_FailedUnitDoesNotStarve`     | integration scenario   | runtime.tick.3, runtime.tick.4, E4        | two eligible units, the scripted skipper failing on the first                           | tick 1 reports an error and no digest; tick 2 examines the other unit                 | retry the failing unit forever               |
| `TestRuntime_StateWriteFailureRetries`    | integration scenario   | runtime.tick.7, runtime.statefile.1, E4   | a state path whose directory is read-only after the first tick                          | the accepted segments stay on the items; the digest is not recorded; the next tick examines the same unit | drop the segments or record the digest       |
| `TestRuntime_NoScanOrWrite`               | integration scenario   | runtime.tick.6, E6                        | a scanner and a writer recording calls, a runner that calls no tool                     | zero Scan, zero SetSkippable calls                                                   | scan in the runtime or write without a tool  |
| `TestRuntime_Timeout`                     | integration scenario   | runtime.tick.3                            | a runner blocking past the timeout                                                      | the tick returns an error, the digest stays unrecorded                                | hang the loop                                |
| `TestRuntime_RunLoopTicksUntilCancel`     | integration scenario   | runtime.run.1                             | a 10 ms interval, a 0 startup delay and a context cancelled after three ticks            | three ticks run one after another with no overlap and `Run` returns on cancel          | start a second tick while one is running     |
| `TestRuntime_AcceptedWriteIsServed`       | integration scenario   | E2, K2, R4, S7                            | real group, fingerprinter, scanner, renderer, tools, factory and store; a scripted runner writing one set | `GET /gallery/skippable/<id>` on the indexer returns the segments the tool wrote; a second tick changes nothing | derive segments at read time                 |
| `TestRuntime_StateFileFormat`             | unit                   | runtime.statefile.1                       | a tick that recorded a cursor and a digest                                              | the JSON carries the cursor key and the unit key → digest map, with no temp file left | write the file in place                      |
| `TestNewRuntime_Validation`               | unit                   | newruntime.1, runtime.withinterval.1, runtime.withtimeout.1, runtime.withstatepath.1, runtime.withitems.1, runtime.withgroup.1, runtime.withfingerprinter.1, runtime.withskipperfactory.1, runtime.withskipperversion.1, E5 | one case each: empty state path, nil lister, group, fingerprinter, factory, zero interval, timeout, skipper version | a constructor error per case | default the interval or the state path |
| `TestRuntime_StartupDelayAndParams`        | integration scenario   | runtime.withstartupdelay.1, runtime.withparams.1 | a runtime with a 200 ms startup delay and non-default params; the same unit digested with the defaults | no tick before the delay and one tick after it; the two digests differ and the second run follows the changed params | digest with hard-coded defaults |
| `TestServe_SkipperFlagOffNoRuntime`        | unit                   | newruntime.1, newfactory.1, E5            | `serve` Setup with `-skipper ""`                                                    | no factory, no runtime, no skipper goroutine, no model call                           | start a ticker anyway                        |
| `TestServe_SkipperFlagsRegistered`         | unit                   | criterion 10                             | `Flagset()`                                                                             | `-skipper` `""`, `-skipperInterval` 1h, `-skipperTimeout` 10m                       | rename a README parameter                    |
| `TestServe_SkipRouteMountedEitherWay`     | integration scenario   | E5                                        | the serve mux with the skipper off and with it on                                        | `/gallery/skippable/<id>` answers 200 in both                                         | gate the route on the model flag             |

## Error management

| Failure                                        | Expected outcome                                                       | Test                                     |
| ---------------------------------------------- | ----------------------------------------------------------------------- | ---------------------------------------- |
| The skipper run fails                           | error from `Tick`, digest and cursor unchanged, the unit stays eligible  | `TestRuntime_FailedUnitDoesNotStarve`    |
| Fewer than two fingerprints                    | the skipper is skipped, no digest recorded, no error surfaced as a model call | `TestRuntime_FewFingerprintsSkip`   |
| The state file cannot be written               | the accepted annotations stay, the digest is not recorded, the next tick retries | `TestRuntime_StateWriteFailureRetries` |
| The state file is missing or corrupt           | an empty state is used: no cursor, no digests                           | `TestRuntime_StateFileFormat`            |
| The skipper run exceeds the timeout             | the run is cancelled, `Tick` returns an error, no digest recorded        | `TestRuntime_Timeout`                    |
| The model flag is empty                        | `NewFactory` refuses, so no factory, no runtime and no goroutine exist   | `TestServe_SkipperFlagOffNoRuntime`       |

## Golden diff

None. No snapshot artifact is altered: the phase adds routes, flags and one goroutine, and every existing shows, serve and frontend assertion stays unedited.

## Removes

None.

## Local facts

- The cursor is the unit key of the last examined unit; unit keys order by show key then season, the order `series.Group.ScanUnits` returns.
- The state file is the only durable runtime state; annotations live on the items (phase 6).

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Live skipper run record (certifies skipper and root)               | After the gates are green: run `kinoview serve -skipper <vision-capable model> -skipperInterval 10s -skipperTimeout 10m <dir>` on a season of two or more episodes, inspect the logs and `curl /gallery/skippable/<id>`, verify the state file, wait two ticks and confirm the second tick makes no model call. | Phase 13 green on `make qa` and the node gates.        | Human records the run, the annotated segments and the second tick's silence; a wrong parameter comes back as a README amendment need. |

## Implementation notes

| Run   | Commit | Command                                                                                                                                        | Result                                                                                                                                                                            |
| ----- | ------ | ---------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| start | c55ed0e | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` · `node cmd/serve/frontend_test/lab.smoke.js` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean; cues/splash all assertions passed, engine 40/40, lab smoke ok              |
| end   | c55ed0e+wip | the six gates in README order, plus `go test ./internal/agents/skipper -run 'TestRuntime_\|TestNewRuntime_Validation' -v -count=1` and `-race -count=3 -shuffle=on`, plus `go test ./cmd/serve -run 'TestServe_SkipperFlagOffNoRuntime\|TestServe_SkipperFlagsRegistered\|TestServe_SkipRouteMountedEitherWay' -v -count=1` and `-race -count=3 -shuffle=on` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 92.7% cover, cmd/serve 81.9% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name: skipper 28 PASS lines (13 tests, 15 subtests), cmd/serve 5 PASS lines (3 tests, 2 subtests), `-race -count=3 -shuffle=on` ok |
| end   | c55ed0e+wip | the same six gates again, then `go test ./internal/agents/skipper -run 'TestRuntime_\|TestNewRuntime_Validation' -race -count=3 -shuffle=on -timeout=180s` twice and `go test ./cmd/serve -run 'TestServe_SkipperFlagOffNoRuntime\|TestServe_SkipperFlagsRegistered\|TestServe_SkipRouteMountedEitherWay' -race -count=3 -shuffle=on -timeout=180s` twice, and both packages whole under `-race -count=3 -shuffle=on` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 92.3% cover, cmd/serve 81.9% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name ok on both passes (fresh seeds) |
| fix-start | c55ed0e+wip | the six gates in README order | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, cmd/serve 81.9% cover, internal/agents/skipper 92.3% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok |
| fix-end   | c55ed0e+wip | the six gates in README order after the `AGENTS.md` `cmd/serve` Package Map edit (`serve_skipper_test.go` listed, `startSkipperRuntime` and `setupSkipper`/`seriesRunner` named) | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, cmd/serve 81.9% cover, internal/agents/skipper 92.3% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; documentation only, no Go change, R17-01 closed |

Andon: none.
Surprises:

- `series` exports no production `CommandRunner`, and the frame renderer of the wiring takes one (`series.NewFrameRenderer(runner, params)`). `serve` owns that process seam beside the wiring (`seriesRunner` in `serve_setup.go`, `Output` and `Pipe` over `os/exec`) instead of editing phase 2's package; `dupl -t 80` reports no new clone group.
- A unit skipped for too few fingerprints also moves the cursor past (clause `runtime.tick.2` fixes only the digest): the unit stays eligible, so without the cursor move a season that cannot fingerprint would be examined on every tick and starve the units after it (E3).
- The state file is `<configDir>/skipper/state.json` with `{"cursor":"<showKey>#<season>","digests":{"<showKey>#<season>":"<digest>"}}`; an unknown or empty cursor starts at the first unit of the order, so a snapshot that lost the cursor unit still makes progress.
- The phase's `Human required` live skipper run record (README Validation policy) is unchanged and remains for the human, as with phases 2-5, 8 and 12.

## Review findings

### Review 17, 2026-12-27

- **R17-01** `minor` · `AGENTS.md:25-28` · check 2 (documentation describing
  changed behaviour updated in the same phase): the `cmd/serve` Package Map
  block enumerates both test files that existed (`serve_setup_test.go`,
  `serve_test.go`) but not the `serve_skipper_test.go` this phase added beside
  them, and the two blurred function lists (`serve.go`:
  `Flagset, Run (server lifecycle), Help/Describe, startServeRoutine`;
  `serve_setup.go`: `Setup: instantiates every subsystem via functional
  options, plus the SeaweedFS supervisor and slivingdoc notebook wiring`) name
  no skipper wiring although the phase added `startSkipperRuntime` to `serve.go`
  and `setupSkipper` plus the `seriesRunner` child seam to `serve_setup.go`.
  The same edit updated the `internal/agents/skipper` block (`runtime.go`) and
  the flag convention line, so the map now disagrees with the directory it
  documents, the same gap R1-04, R2-02, R3-01, R9-01 and R12-01 closed for
  earlier phases · add `serve_skipper_test.go` to the `cmd/serve` block and name
  the skipper wiring on the `serve.go` and `serve_setup.go` lines.
- Verified good: the written interface matches the signed `Interface` block
  token-for-token after gofmt doc-comment formatting (`Runtime`,
  `RuntimeOption`, the ten `With…` options, `New`); the package exports
  exactly those members and no other (`runtime`, `state`, `readState`,
  `writeState`, `unitKey`, `waitFor` stay unexported, and the placeholder
  `type runtime struct{}` in the block is filled as the block's comment
  allows); the scenario test `TestRuntime_AcceptedWriteIsServed` wires the real
  `series.Group`, fingerprinter, scanner, frame renderer, tools, factory and
  store and serves the accepted write over `GET /gallery/skippable/{id}`, and
  `TestServe_SkipRouteMountedEitherWay` drives the real `Setup` and
  `c.mux` either way; no golden exists in the tree and the four frontend
  assertion scripts (`cues`, `engine`, `splash`, `lab.smoke`) are unmodified by
  this phase (only the new `skippable.test.js` from phase 8 is untracked in
  `frontend_test/`); all 12 Acceptance rows, all 13 Test cases rows and all 6
  Error management rows map to a named live test that passes by name (28 PASS
  lines: 13 tests, 15 subtests in `internal/agents/skipper`; 5 PASS lines: 3
  tests, 2 subtests in `cmd/serve`).
- Verified good: `runtime.tick.1` … `runtime.tick.7`, `runtime.run.1` and
  `runtime.statefile.1` traced through `Tick` → `nextUnit`/`cursorIndex` →
  `eligible` → `examine` → `ensureFingerprints`/`runSkipper`/`advance`: an
  unknown or empty cursor starts at the first unit of the order, wrapping is
  `(start+offset+len)%len`, the digest compares against
  `series.Digest(unit, r.params, r.skipperVersion)` with the runtime's own
  params, a failed run and a skip both move the cursor but leave the digest
  unrecorded, and a failed `writeState` leaves the on-disk state (cursor and
  digests) untouched so the next tick re-picks the same unit (the in-memory
  `state` copy is discarded, so no partial state leaks).
- Note: clause `runtime.tick.3` read in isolation ("the digest and the cursor
  are persisted only after the run returned nil") would forbid the cursor write
  on the few-fingerprints path, where no run happens; the code persists the
  cursor there (start of the Surprises list). `runtime.tick.2` constrains only
  the digest on that path and E3's no-starvation rule needs the cursor to
  advance, so the specific clause governs; recorded as a caveat, not a finding.
- Note: the seven `runtime.with….1` refusal clauses are proved by
  `TestNewRuntime_Validation`'s subtests and named in its `## Test cases` row,
  but no subtest name or comment carries the clause ID itself (the test comment
  says "each `With…` refusal"). Composition phases carry no
  clause-naming rule, so this is a caveat only.

### Review 18, 2026-12-27

- Findings: none. R17-01 verified closed: the `cmd/serve` Package Map block in
  `AGENTS.md:20-29` lists `serve_skipper_test.go` beside `serve_setup_test.go`
  and `serve_test.go`, and both blurbs name the skipper wiring
  (`startSkipperRuntime` on the `serve.go` line, `setupSkipper` over the
  `seriesRunner` child seam on the `serve_setup.go` line).
- Verified good (post-rename review of node 13, `editor`→`skipper`): the written
  interface still matches this phase's signed `Interface` block token-for-token
  after gofmt doc-comment formatting — `Runtime` (`Tick`, `Run` with every
  clause comment), `RuntimeOption`, the ten options `WithInterval` … `WithSkipperVersion`, and `New`; `go doc ./internal/agents/skipper`
  lists no public member beyond the declared ones (the phase-12 exports
  `Runner`/`FactoryOption`/`WithModel`/`WithConfigDir`/`WithRunner`/`WithSeries`/`WithWriter`/
  `NewFactory`), and `runtime`, `state`, `readState`, `writeState`, `unitKey`,
  `cursorIndex`, `waitFor` stay unexported.
- Verified good: the rename left nothing inconsistent in this node's surface —
  flags `-skipper` (default `""`), `-skipperInterval` (1h),
  `-skipperTimeout` (10m) in `cmd/serve/serve.go:387-389`, state path
  `<configDir>/skipper/state.json` (`cmd/serve/serve_setup.go:303`), helpers
  `startSkipperRuntime` (`serve.go:306`) and `setupSkipper`
  (`serve_setup.go:276`), `cmd/serve/serve_skipper_test.go`, digest parameter
  `series.SkipperVersion` with JSON key `skipperVersion`
  (`internal/series/digest.go:25`), clauses `runtime.*`/`newruntime.1` and
  `agents.SkipperFactory`; a case-insensitive search of the tree finds `editor`
  only inside the README rename journal line and the two phase-12 notes that
  record the rename, and no file name carries it.
- Verified good: real children wired — `setupSkipper` builds
  `series.NewGroup()`, `series.NewExtractor(params)`,
  `series.NewFingerprinter(ext, params, cacheDir)`, `series.NewScanner(params)`,
  `series.NewFrameRenderer(seriesRunner{}, params)`, the factory and then
  `skipper.New(...)`; `TestRuntime_AcceptedWriteIsServed` drives the real group,
  fingerprinter, scanner, frame renderer, tools, factory and store and serves
  the accepted write over `GET /gallery/skippable/{id}`, while
  `TestServe_SkipRouteMountedEitherWay` drives the real `Setup` and `c.mux` with
  the skipper off and on. No golden exists in the tree, both pre-existing
  `testdata` directories are unmodified, and the four frontend assertion scripts
  (`cues`, `engine`, `splash`, `lab.smoke`) stay unedited (only phase 8's
  `skippable.test.js` is new in `frontend_test/`).
- Verified good: all 12 Acceptance rows, all 13 Test cases rows and all 6 Error
  management rows map to a named live test that passes by name (28 PASS lines in
  `internal/agents/skipper`: 13 tests, 15 subtests, plus the extra
  `TestRuntime_OneEpisodeUnitNotEligible`; 5 PASS lines in `cmd/serve`: 3 tests
  and 2 subtests for the `TestServe_Skipper|TestServe_SkipRouteMountedEitherWay`
  slice).
- Verified good: no fixed `time.Sleep` poll in the touched tests —
  `TestRuntime_RunLoopTicksUntilCancel` and `TestRuntime_StartupDelayAndParams`
  poll with `testboil.CheckTrueWithinTimeout`, and none of
  `internal/agents/skipper`, `internal/series` or `cmd/serve` contains a sleep.
- Note: the ten option doc comments and the `New` comment are gofmt-indented
  (the `(runtime.with….1)` line as an indented block), the same token-for-token
  reading round 17 verified; a literal text diff against the block still differs
  in leading whitespace only.