# Phase 12 — Skipper agent

**Parent:** skipper · **Class:** contract · [README](README.md)

## Goal

One agent run per scan unit: it sees the scanner's candidates, looks at rendered frames, and succeeds only when `series_write_skippable` accepted one complete annotation set.

## Interface

Written to `internal/agents/interfaces.go` (the two contracts) and `internal/agents/skipper/skipper.go` (package `skipper`: the factory and one bound skipper).

```go
package agents

import (
	"context"

	"github.com/baalimago/kinoview/internal/series"
)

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
```

```go
package skipper

import (
	"context"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/series"
)

// Runner performs one model run over the tools it is given. The production
// runner is a clai agent with the model, the config dir and a tool-call budget.
type Runner interface {
	// Run runs the model once with prompt and tools until it answers or its
	// tool-call budget is spent.
	//  (runner.run.1) Only the given tools are offered to the model, and the run
	//  returns nil when the model answers. (R7, R2)
	Run(ctx context.Context, prompt string, tools []models.LLMTool) error
}

// factory is the SkipperFactory implementation; NewFactory fills it from the
// options, and its fields belong to the package.
type factory struct{}

// FactoryOption configures NewFactory.
type FactoryOption func(*factory)

// WithModel sets the vision-capable model.
//  (withmodel.1) The model is used for every run; an empty model is refused by
//  NewFactory, so no skipper exists without one. (E5)
func WithModel(model string) FactoryOption

// WithConfigDir sets the clai config directory the run's agent reads.
//  (withconfigdir.1) An empty directory is refused by NewFactory. (R2)
func WithConfigDir(dir string) FactoryOption

// WithSeries sets the fingerprinter, scanner and renderer the three tools use.
//  (withseries.1) The three tools of a bound skipper use exactly these values,
//  and a nil one is refused by NewFactory. (E1, E6)
func WithSeries(fp series.Fingerprinter, sc series.Scanner, fr series.FrameRenderer) FactoryOption

// WithWriter sets the skippable writer the write tool uses.
//  (withwriter.1) Every accepted write goes through this writer and a nil one
//  is refused by NewFactory. (R3)
func WithWriter(w agents.SkippableWriter) FactoryOption

// WithRunner replaces the model run.
//  (withrunner.1) With a runner set, no clai agent and no model call exists.
//  (R2)
func WithRunner(r Runner) FactoryOption

// NewFactory returns the SkipperFactory.
//  (newfactory.1) An empty model, an empty config dir, or a nil fingerprinter,
//  scanner, renderer or writer is an error: without them no skipper exists.
//  (E5)
func NewFactory(opts ...FactoryOption) (agents.SkipperFactory, error)
```

Consumes: `series.ScanUnit` (phase 1); `series.Fingerprinter` (phase 3); `series.Scanner` (phase 4); `series.FrameRenderer` (phase 5); `agents.SkippableWriter` (phase 6); the three tool constructors of phases 9, 10 and 11; `models.LLMTool` (clai).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                                  | Proof                                    |
| --- | -------------------------------------------------------------------------------- | --------------------------------------- | ---------------------------------------- |
| 1   | `AnalyzeSeries` returns nil only after the write tool accepted a set               | skipper.analyzeseries.1, E2, E4, R3      | `TestSkipperContract_WriteAccepted`         |
| 2   | A run that never writes returns an error and no annotation                        | skipper.analyzeseries.1, E4              | `TestSkipperContract_NoWrite`               |
| 3   | Exactly one model run happens per call, with only the three series tools           | skipper.analyzeseries.2, R2, R7          | `TestSkipperContract_OneRunOneToolSet`      |
| 4   | Every tool given to the run is bound to the unit                                   | skipper.analyzeseries.4, E1              | `TestSkipperContract_ToolsBoundToUnit`      |
| 5   | A model or tool failure returns an error and leaves annotations untouched          | skipper.analyzeseries.3, E4, R3          | `TestSkipperContract_RunFailure`            |
| 6   | The prompt says candidates prove repetition, not skippability                      | skipper.analyzeseries.5, R6, E2          | `TestSkipperContract_Prompt`                |
| 7   | A unit of one episode cannot be bound                                              | skipperfactory.bind.1, E1, E6            | `TestSkipperFactory_BindFewEpisodes`        |
| 8   | Two binds are independent                                                          | skipperfactory.bind.2, E1                | `TestSkipperFactory_BindIndependent`        |
| 9   | A factory without a model or a dependency is refused                               | newfactory.1, withmodel.1, withconfigdir.1, withseries.1, withwriter.1, E5 | `TestNewFactory_Validation` |
| 10  | Gates are green at phase start and twice at phase end                             | —                                       | `make qa` and the five gate commands       |

## Test cases

| Test                                    | Level          | Proves                                     | Given                                                                  | Then                                                                        | Must not                                    |
| --------------------------------------- | -------------- | ------------------------------------------ | ---------------------------------------------------------------------- | --------------------------------------------------------------------------- | ------------------------------------------- |
| `TestSkipperContract_WriteAccepted`       | contract suite | skipper.analyzeseries.1, E2, E4, R3        | a scripted runner calling find, render then a valid write                | `AnalyzeSeries` returns nil and the writer recorded exactly one set          | need two writes to succeed                   |
| `TestSkipperContract_NoWrite`             | contract suite | skipper.analyzeseries.1, E4                | a runner that calls find and render only                                 | an error naming the missing write and zero writer calls                      | return nil on a run that wrote nothing       |
| `TestSkipperContract_OneRunOneToolSet`    | contract suite | skipper.analyzeseries.2, R2, R7            | a recording runner                                                       | called once; the tool names are exactly `series_find_repeats`, `series_render_frames`, `series_write_skippable` | offer a file, shell, browser or network tool |
| `TestSkipperContract_ToolsBoundToUnit`    | contract suite | skipper.analyzeseries.4, E1                | a runner calling the write tool with an id outside the unit              | the tool errors and the writer is not called                                 | rewrite the id to a unit episode             |
| `TestSkipperContract_RunFailure`          | contract suite | skipper.analyzeseries.3, E4, R3            | a runner returning an error; a runner calling a write the writer refuses; a runner writing a valid set and then failing or being cancelled | an error returned, zero accepted writes, the writer never called after a write-then-fail | mark the run as done, or store the staged set of a failed run |
| `TestSkipperContract_Prompt`              | contract suite | skipper.analyzeseries.5, R6, E2            | the prompt captured by the runner                                         | names the three tools, the six kinds, repetition-not-skippability and whole-set replacement | tell the model to trust the scanner's score |
| `TestSkipperContract_FakeRunnerNoModel`   | contract suite | withrunner.1, R2                           | a factory built with `WithRunner`                                        | no clai agent is constructed and no model call happens                       | call the network                            |
| `TestSkipperFactory_BindFewEpisodes`      | unit           | skipperfactory.bind.1, E1, E6               | a unit with one episode                                                  | a bind error naming the episode count                                        | bind a skipper that can never find a repeat  |
| `TestSkipperFactory_BindIndependent`      | unit           | skipperfactory.bind.2, E1                   | two units bound through one factory                                      | the skippers' tools refuse the other unit's ids                               | share one tool set between units             |
| `TestNewFactory_Validation`              | unit           | newfactory.1, withmodel.1, withconfigdir.1, withseries.1, withwriter.1, E5 | one case each: empty model, empty config dir, nil fingerprinter, scanner, renderer, writer | a constructor error per case, and a full factory passes the writer and the three series values into every bound skipper | fall back to a default model |
| `TestSkipperFactory_DefaultRunner`        | unit           | runner.run.1, R7                           | the production runner over a stub querier returning a final answer         | the run offers only the given tools and returns nil on the answer             | add a tool the caller did not pass           |

## Error management

| Failure                                     | Expected outcome                                             | Test                                  |
| ------------------------------------------- | ------------------------------------------------------------- | ------------------------------------- |
| The run ends without an accepted write      | error; annotations untouched                                  | `TestSkipperContract_NoWrite`          |
| The runner returns an error or ctx cancels  | error returned; annotations untouched, even after a valid write staged | `TestSkipperContract_RunFailure`       |
| The model calls the write tool with a bad set | the tool's error, the run may continue, the analysis fails   | `TestSkipperContract_RunFailure`       |
| Empty model in the factory                  | constructor error; no skipper exists                           | `TestNewFactory_Validation`           |
| A unit with fewer than two episodes         | bind error                                                    | `TestSkipperFactory_BindFewEpisodes`   |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Live skipper run record (certifies skipper and root)               | After phase 13 wires the runtime: the gates drive the skipper through a scripted runner, so a real vision model's judgement is only exercised here. | Phase 13 done and green on `make qa`.                  | Human runs the live skipper run check of the README Validation policy and records the annotated segments and the second tick's lack of a model call. |

## Implementation notes

| Run   | Commit | Command                                                                                                                                        | Result                                                                                                                                                                            |
| ----- | ------ | ---------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| start | c55ed0e | `go build -o kinoview .` · `make qa` · `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` · `node cmd/serve/frontend_test/lab.smoke.js` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean; cues/splash all assertions passed, engine 40/40, lab smoke ok              |
| end   | c55ed0e+wip | same six gates in README order, plus `go test ./internal/agents/skipper -run 'TestSkipperContract_\|TestSkipperFactory_\|TestNewFactory_Validation' -v -count=1` and `-race -count=3 -shuffle=on` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 91.7% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name 39 PASS lines (11 tests, 28 subtests), `-race -count=3 -shuffle=on` ok |
| end   | c55ed0e+wip | same gates in reverse node order (lab, splash, engine, cues, `make qa`, build) plus `go test ./internal/agents/skipper -run 'TestSkipperContract_\|TestSkipperFactory_\|TestNewFactory_Validation' -v -race -count=3 -shuffle=on -timeout=180s` | all exit 0: lab smoke ok, splash/cues all assertions passed, engine 40/40; `make qa` 25 packages ok, 25 dupl clone groups, internal/agents/skipper 91.7% cover; build ok; acceptance by name ok (seed 1798381554631877612) |
| fix-start | c55ed0e+wip | the six gates in README order plus `go test ./internal/agents/skipper -run 'TestSkipperContract_\|TestSkipperFactory_\|TestNewFactory_Validation' -race -count=3 -shuffle=on -timeout=180s` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 91.7% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name ok |
| fix-end   | c55ed0e+wip | the six gates in README order plus `go test ./internal/agents/skipper -run 'TestSkipperContract_\|TestSkipperFactory_\|TestNewFactory_Validation' -v -count=1` and `-race -count=3 -shuffle=on -timeout=180s` | all exit 0: build ok; `make qa` 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 92.0% cover; cues/splash all assertions passed, engine 40/40, lab smoke ok; acceptance by name 41 PASS lines (11 tests, 30 subtests), `-race -count=3 -shuffle=on` ok |

Andon: none.
Surprises:

- The `factory` struct is declared empty in the interface block, its fields "belong to the package": it holds the model, the config dir, the three series values, the writer and the optional runner.
- The contract suite proves a write happened through a staging `agents.SkippableWriter` (one `writeStager` per `AnalyzeSeries` call, around the injected writer) rather than a wrapped tool: the write tool calls `SetSkippable` exactly once on an accepted set and never on a refused one, so a staged set is the proof of `skipper.analyzeseries.1` and the tools stay unwrapped (the render tool keeps its `PartsCaller` interface). The stager holds the last accepted set and calls the injected writer only after `runner.Run` returns nil, so a run that writes a valid set and then fails or is cancelled stores nothing (`skipper.analyzeseries.3`); a writer that refuses the set at that commit fails the analysis.
- `clai`'s `agent.Agent` exposes no seam to inject a querier, so the production runner carries its own: `claiRunner.newQuerier` builds the model seam (production: `newClaiQuerier`, one `agent.Agent` with the model, the config dir, the prompt, only the run's tools and a 12-call budget) and `TestSkipperFactory_DefaultRunner` substitutes a stub querier to prove `runner.run.1`; an unknown model makes `agent.Setup` fail locally, so the error path runs without a network call.
- A tool-call budget of 12 is a package constant (one find, the candidate renders, one write plus retries); the README names no skipper budget parameter, so it is not a new policy value.
- `AGENTS.md` Package Map gained the `internal/agents/skipper` block and `Skipper, SkipperFactory` on the `interfaces.go` line, matching the convention findings R1-04, R2-02, R3-01, R9-01 and R12-01 enforced in earlier phases.

## Review findings

### Review 15, 2026-12-27

- **R15-01** `minor` · `internal/agents/skipper/skipper.go:192-198` · clause `skipper.analyzeseries.3` (`(E4, R3)`): the clause says a model, tool or context failure "leaves every annotation untouched", while E4 qualifies the guarantee to "a failure before an accepted write". The code only holds the qualified reading: a runner that calls `series_write_skippable` with a valid set — the injected writer accepts it and replaces the whole scan-unit set — and then fails (the next model turn errors, or the run's context deadline cancels it) makes `AnalyzeSeries` return `skipper: analyze "…" season N: skipper: model run: …` although the stored segments were already replaced; the `## Error management` row ("The runner returns an error or ctx cancels · error returned; annotations untouched") and `TestSkipperContract_RunFailure` (all three subtests fail before any accepted write) both state the unqualified reading · hold the validated set in `writeRecorder` and call the inner writer only once `runner.Run` returns nil (counting the set as accepted at that point), or have the clause and the Error management row amended to E4's "before an accepted write" wording — and add a `TestSkipperContract_RunFailure` subtest where the runner writes and then fails.
- **R15-02** `minor` · `phase-12-skipper-agent.md:179-180` and the phase 12 `work` journal line in `README.md`: the recorded gate result says `make qa` "24 packages ok", while both live `make qa` passes of this review report 25 `ok` packages (`go list ./...` = 27 packages, 2 with no test files): phase 12 added `internal/agents/skipper`, taking the tested packages from 24 to 25. The other recorded values match the live output (`25 dupl clone groups`, `internal/agents/skipper 91.7% cover`, staticcheck/gofumpt/vet/fix clean) · correct the two Implementation notes rows and the README phase 12 work journal line to 25 packages ok.
- Verified good: the interface matches the signed block token-for-token and the package exports only the declared members (`Runner`, `FactoryOption`, `WithModel`, `WithConfigDir`, `WithSeries`, `WithWriter`, `WithRunner`, `NewFactory`); all 11 test-case rows are named and exercised (39 PASS lines: 11 tests, 28 subtests); the gates ran twice in one session in different order with identical results; phases 1-11 files are untouched by this phase (`internal/series/*` 15:01, `internal/agents/tools/series_*` 15:36-16:15, phase 12 work 16:22-16:24) and `internal/agents/interfaces.go` matches phase 6's signed `SkippableWriter` block; `internal/agents/skipper` covers 91.7% of statements (lowest function `runTools` 70.0%); the production runner hands clai exactly the three run tools (`WithTools`), and `newClaiQuerier` starts any `<configDir>/mcpServers` children at `Setup` without offering them to the model.
### Review 16, 2026-12-27

Findings: none. R15-01 and R15-02 verified resolved.

Verified-good notes:

- **R15-01 resolved.** `internal/agents/skipper/skipper.go:186-271`: `AnalyzeSeries`
  now wraps the injected writer in a per-call `writeStager`
  (`stager := &writeStager{inner: e.writer}` → `runTools(stager)`), whose
  `SetSkippable` only stages the last set the write tool accepted, and calls
  the injected `agents.SkippableWriter` once, in `stager.commit()`, after
  `runner.Run` returned nil. Every other exit of `AnalyzeSeries` — tool
  construction (`runTools`), a non-nil `runner.Run` error (model error, ctx
  cancel, budget spent without an answer) and a staging-less run (missing-write
  error) — returns before `commit()`, so a write-then-fail leaves every
  annotation untouched and the unqualified clause `skipper.analyzeseries.3`
  ("leaves every annotation untouched") now holds in the code, not only in
  E4's "before an accepted write" reading. Pure staging, no product code
  outside `skipper.go` touched.
- The exact failure scenario of R15 is now covered: `TestSkipperContract_RunFailure`
  gained `write then runner error` and `write then cancelled context`, both
  asserting the error wraps the failure and `writer.calls() == 0` /
  `accepted() == 0` after a valid accepted write; the pre-existing `refused
  write` subtest now walks the commit path (`commit` → `inner.SetSkippable`
  error wraps the refusal: `store the accepted series_write_skippable write:
  …`), and `NoWrite`, `WriteAccepted` and `BindIndependent` still hold under
  the stager. `## Test cases` and `## Error management` state the new
  behaviour ("even after a valid write staged", "the writer never called after
  a write-then-fail"); the signed `Interface` block in
  `internal/agents/interfaces.go:67-86` is unchanged (the stricter clause text
  is met, not weakened).
- **R15-02 resolved.** `phase-12-skipper-agent.md:178-182` and the phase 12
  `work` journal line (`README.md:393`) now read `25 packages ok`; both live
  `make qa` passes of this review report 25 `ok` packages (`go list ./...` =
  27, 2 with no test files). No other phase-12 record still claims 24 — every
  remaining `24 packages ok` hit in the README belongs to phases 1-11, where
  24 was the correct count.
- No fixed sleeps anywhere in the changed package (`grep time.Sleep|time.After
  internal/agents/skipper/` = none), so no flake source of that kind; the
  maintainer's standing instruction (a fixed-sleep flake is fixed by replacing
  the sleep with a testboil polling check) needs no action here.
- Gates twice in one session, two different random orders, both passes
  unedited (`internal/agents/skipper` mtimes 16:30 unchanged by `gofumpt -w`)
  and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0
  (twice, 25 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone
  groups, internal/agents/skipper 92.0% cover both); `node
  cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0
  (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name
  `go test ./internal/agents/skipper -run
  'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v
  -count=1` 41 PASS lines (11 tests, 30 subtests) twice, `-race -count=3
  -shuffle=on -timeout=180s` exit 0 twice (fresh seeds).

### Review 18, 2026-12-27

Findings: none. R15-01 and R15-02 remain resolved after the maintainer's
`editor`→`skipper` rename; nothing in phase 12 regressed.

Verified-good notes:

- **Interface matches token-for-token after formatting.** The two signed blocks
  still match the code: `internal/agents/interfaces.go:64-96` (`agents.Skipper`
  with `AnalyzeSeries(ctx context.Context) error`, `agents.SkipperFactory` with
  `Bind(unit series.ScanUnit) (Skipper, error)`) and package `skipper`
  (`internal/agents/skipper/skipper.go:30` `Runner`, `:51` `FactoryOption`,
  `:57` `WithModel`, `:66` `WithConfigDir`, `:76` `WithSeries`, `:88`
  `WithWriter`, `:98` `WithRunner`, `:109` `NewFactory`). The package exports no
  undeclared member: the only other exports are `runtime.go`'s `Runtime`,
  `RuntimeOption`, `With*`, `New`, declared by phase 13's signed block
  (`phase-13-skipper-runtime-and-wiring.md`), which the rename updated in the
  same edit.
- **Every clause is named by a test through the interface.** All 14 IDs —
  `skipper.analyzeseries.1-5`, `skipperfactory.bind.1-2`, `runner.run.1`,
  `withmodel.1`, `withconfigdir.1`, `withseries.1`, `withwriter.1`,
  `withrunner.1`, `newfactory.1` — appear as clause markers in
  `skipper_contract_test.go` / `skipper_test.go`, and the 11 test-case rows run
  through the bound `agents.Skipper` (acceptance by name: 69 `=== RUN` lines =
  24 tests + 45 subtests, every one PASS; 41 `--- PASS` markers for the 11
  rows of this phase). The contract suite iterates
  `skipperImplementations()` = `NewFactory`; `runtime_test.go`'s
  `bindRecorder` is a phase-13 runtime stub child, not a second skipper
  implementation.
- **Rename is complete and consistent.** `series.SkipperVersion`
  (`internal/series/digest.go:25`, digest JSON `skipperVersion`, exercised by
  `TestDigestContract_SkipperVersion`), the flags `-skipper`,
  `-skipperInterval`, `-skipperTimeout` (`cmd/serve/serve.go:387-389`), the
  state path `<configDir>/skipper/state.json`
  (`cmd/serve/serve_setup.go:303`), `agents.Skipper`/`agents.SkipperFactory`,
  package `internal/agents/skipper` (`skipper.go`, `skipper_contract_test.go`,
  `skipper_test.go`, `runtime.go`) and `AGENTS.md:63-74` all say skipper. A
  case-insensitive search of the tree finds `editor` only in the README rename
  journal line itself; no phase file, doc, comment, test name or flag keeps the
  old name.
- **R15-01 still holds.** `AnalyzeSeries`
  (`internal/agents/skipper/skipper.go:186-201`) still stages the write in
  `writeStager` and calls the injected writer once, in `commit()`, only after
  `runner.Run` returned nil.
- **No fixed sleeps.** `time.Sleep`/`time.After` appear nowhere in
  `internal/agents/skipper/*_test.go`, so the maintainer's standing rule needs
  no action here.
- **Gates twice in two different random orders.** `go build -o kinoview .`
  exit 0 (twice); `make qa` exit 0 twice (25 packages ok, staticcheck / gofumpt
  / vet / fix clean, 25 dupl clone groups, `internal/agents/skipper` 92.7% and
  92.3% cover, file mtimes unchanged so `gofumpt -w` rewrote nothing); `node
  cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0
  (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name
  `go test ./internal/agents/skipper -run
  'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v
  -count=1` 41 PASS lines twice, and `-race -count=3 -shuffle=on -timeout=180s`
  exit 0 twice (fresh seeds 1798386937698212087, 1798387039596881930 and
  1798387041830174830 across three runs). One
  earlier `make qa` at load average ~17 on 8 cores hit the recorded A02
  host-saturation flake (`internal/media/storage` 30s package timeout while
  `Test_streamMkvToMp4_withSeek` waited on ffmpeg); the next two `make qa`
  passes were green, and the package is untouched by this phase.
