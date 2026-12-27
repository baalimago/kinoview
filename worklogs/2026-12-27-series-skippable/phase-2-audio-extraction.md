# Phase 2 — Audio extraction

**Parent:** series · **Class:** contract · [README](README.md)

## Goal

Decode an episode's audio to 8 kHz mono PCM over a pipe, at nice 19, inside the head/tail window, with absolute media timestamps and no temporary files.

## Interface

Written to `internal/series/extract.go`.

```go
package series

import (
	"context"
	"io"
)

// AudioSpan is one decoded span of a media file: 8 kHz mono 16-bit PCM and the
// absolute media time of its first sample. (S6)
type AudioSpan struct {
	StartSec float64 `json:"startSec"`
	PCM      []int16 `json:"-"`
}

// CommandRunner executes the external decoders the series paths use.
type CommandRunner interface {
	// Output runs the command to completion and returns its stdout.
	//  (commandrunner.output.1) A non-zero exit returns an error carrying the
	//  command's drained stderr. (S6)
	Output(ctx context.Context, name string, args ...string) ([]byte, error)

	// Pipe starts the command and returns its stdout stream and a wait func
	// that reaps it and reports its exit.
	//  (commandrunner.pipe.1) The runner drains the child's stderr, so a child
	//  writing any amount of stderr never blocks the stream, and cancelling ctx
	//  kills the child. (S6)
	Pipe(ctx context.Context, name string, args ...string) (stdout io.ReadCloser, wait func() error, err error)
}

// Extractor decodes the audio of one media file to 8 kHz mono PCM. (S6)
type Extractor interface {
	// Extract decodes the spans of path that window selects and returns them
	// in ascending start time.
	//  (extractor.extract.1) The decode command is `nice -n <NiceLevel>
	//  ffmpeg`, reading path and writing `-ar <SampleRate> -ac 1 -f s16le` PCM
	//  to stdout; no output file is written. (S6)
	//  (extractor.extract.2) A zero Window decodes the whole file once; a
	//  non-zero Window decodes the first HeadSec seconds and the last TailSec
	//  seconds, and where the two spans overlap the shared audio is decoded
	//  once, so no returned sample appears twice. (S6)
	//  (extractor.extract.3) Every span's StartSec is the absolute media time
	//  of its first sample: 0 for the head span and duration-TailSec (shifted
	//  by the deduplicated overlap) for the tail span. (S6)
	//  (extractor.extract.4) Cancelling ctx stops the decode, kills the child
	//  and returns an error wrapping ctx's error. (S6)
	//  (extractor.extract.5) A trailing half sample from a stream cut short is
	//  dropped, so every returned span holds whole 16-bit samples. (S6)
	//  (extractor.extract.6) A decode or duration-probe failure returns an
	//  error and no spans. (S6)
	Extract(ctx context.Context, path string, window Window) ([]AudioSpan, error)
}

// ExtractorOption configures NewExtractor.
type ExtractorOption func(*extractor)

// WithRunner replaces the command runner (tests).
//  (withrunner.1) A head/tail and a full decode both go through the given
//  runner and no child process is spawned. (S6)
func WithRunner(r CommandRunner) ExtractorOption

// NewExtractor returns an Extractor that decodes with p's sample rate and nice
// level; with no option it uses the real command runner.
//  (newextractor.1)
func NewExtractor(p Params, opts ...ExtractorOption) Extractor
```

Consumes: `series.Params`, `series.Window` (phase 1).

## Acceptance criteria

| #   | Criterion                                                             | Proves                                    | Proof                                |
| --- | --------------------------------------------------------------------- | ----------------------------------------- | ------------------------------------ |
| 1   | The decode is `nice -n 19 ffmpeg … -ar 8000 -ac 1 -f s16le -`         | extractor.extract.1, S6                   | `TestExtractorContract_Args`         |
| 2   | A zero window decodes the file once, with no overlap                  | extractor.extract.2                       | `TestExtractorContract_FullScan`     |
| 3   | Head and tail spans share no sample, and a short file yields one span | extractor.extract.2                       | `TestExtractorContract_Overlap`      |
| 4   | Every span carries its absolute media start time                      | extractor.extract.3, S6                   | `TestExtractorContract_Timestamps`   |
| 5   | A cancelled context kills the child and returns the context's error   | extractor.extract.4, commandrunner.pipe.1 | `TestExtractorContract_Cancel`       |
| 6   | A chatty stderr never blocks a decode                                 | commandrunner.pipe.1, S6                  | `TestDefaultRunner_DrainsStderr`     |
| 7   | A failed decode or probe returns an error and no spans                | extractor.extract.6                       | `TestExtractorContract_Failures`     |
| 8   | A half sample at the end of a stream is dropped                       | extractor.extract.5                       | `TestExtractorContract_HalfSample`   |
| 9   | Gates are green at phase start and twice at phase end                 | —                                         | `make qa` and the five gate commands |
| 10  | A negative window side clamps to zero and never widens to a full scan | extractor.extract.2                       | `TestExtractorContract_NegativeWindow` |

## Test cases

| Test                                 | Level          | Proves                                       | Given                                                            | Then                                                               | Must not                                        |
| ------------------------------------ | -------------- | -------------------------------------------- | ---------------------------------------------------------------- | ------------------------------------------------------------------ | ----------------------------------------------- |
| `TestExtractorContract_Args`         | contract suite | extractor.extract.1, S6                      | the test runner recording name and args for a 60 s window        | command `nice`, args `-n 19 ffmpeg … -ar 8000 -ac 1 -f s16le -`    | write an output file or skip `nice`             |
| `TestExtractorContract_FullScan`     | contract suite | extractor.extract.2                          | zero window, canned 4 s of PCM                                   | one span starting at 0 with all samples                            | decode the file twice                           |
| `TestExtractorContract_Overlap`      | contract suite | extractor.extract.2                          | head 480 s tail 240 s on a 300 s file                            | one span, the whole file, no duplicated sample                     | return two overlapping spans                    |
| `TestExtractorContract_Timestamps`   | contract suite | extractor.extract.3, S6                      | 3600 s file, head 480 s tail 240 s                               | head StartSec 0, tail StartSec 3360                                | stamp the tail span with 0                      |
| `TestExtractorContract_SampleRate`   | contract suite | extractor.extract.1                          | params with SampleRate 16000 and NiceLevel 5                     | args carry `-ar 16000` and `nice -n 5`                             | hard-code 8000 or 19                            |
| `TestExtractorContract_Cancel`       | contract suite | extractor.extract.4, commandrunner.pipe.1    | a runner whose stream blocks until ctx is cancelled              | Extract returns promptly with an error wrapping `context.Canceled` | leave the child running                         |
| `TestExtractorContract_Failures`     | contract suite | extractor.extract.6                          | a runner failing the probe; a runner failing the decode          | error, nil spans                                                   | return partial spans                            |
| `TestExtractorContract_HalfSample`   | contract suite | extractor.extract.5                          | canned stream of 7 bytes                                         | one span of 3 samples                                              | panic or keep a truncated sample                |
| `TestExtractorContract_ZeroDuration` | contract suite | extractor.extract.3                          | a probe reporting 0 s                                            | no spans, no error                                                 | divide by zero or ask ffmpeg for a negative off |
| `TestExtractorContract_NegativeWindow` | contract suite | extractor.extract.2                        | a negative head side with a 4 s tail on a 10 s file; a negative-only window | only the tail decodes, and a negative-only window decodes nothing, while `Params.ScanMode` reports headtail | decode the whole file for a non-zero window |
| `TestDefaultRunner_DrainsStderr`     | unit           | commandrunner.pipe.1, commandrunner.output.1 | real runner over `sh -c` writing 200 KB to stderr over a pipe    | the pipe drains and wait returns nil                               | deadlock or lose the stderr text                |
| `TestDefaultRunner_Cancel`           | unit           | commandrunner.pipe.1                         | real runner over `sleep 30` with a context cancelled after 50 ms | wait returns promptly, the child is gone                           | wait for the full sleep                         |
| `TestNewExtractor_Defaults`          | unit           | newextractor.1                               | NewExtractor with no option                                      | a non-nil Extractor that uses the real runner                      | require network or a media file at construction |
| `TestNewExtractor_WithRunner`        | unit           | withrunner.1                                 | NewExtractor with a recording fake runner                        | every decode went through the fake, no process spawned             | shell out despite the option                    |

## Error management

| Failure                          | Expected outcome                                               | Test                                 |
| -------------------------------- | -------------------------------------------------------------- | ------------------------------------ |
| ffmpeg exits non-zero            | error naming the command and its drained stderr; no spans      | `TestExtractorContract_Failures`     |
| ffprobe cannot read the duration | error; no spans                                                | `TestExtractorContract_Failures`     |
| ctx cancelled during the decode  | child killed, error wrapping `context.Canceled`                | `TestExtractorContract_Cancel`       |
| Media file of zero duration      | no spans, no error                                             | `TestExtractorContract_ZeroDuration` |
| Stream ends mid-sample           | the half sample is dropped, the remaining samples are returned | `TestExtractorContract_HalfSample`   |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

| Artifact                                                       | Stopping point                                                                                                                                        | Pre-agent steps                                         | Post-agent steps                                                                                                             |
| -------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Scan calibration record for one real season (certifies series) | After the gates are green: the automated suite drives extraction through a fake runner, so a real 8 kHz decode of a real episode is only proven here. | Phase 2, 3, 4 and 5 implemented and green on `make qa`. | Human runs the scan calibration of the README Validation policy; any parameter change needs a README amendment and sign-off. |

## Implementation notes

| Event     | Date       | Actor | Gates                                                            | Result   |
| --------- | ---------- | ----- | ---------------------------------------------------------------- | -------- |
| fix-start | 2026-12-27 | fix   | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| fix-end   | 2026-12-27 | fix   | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| start | 2026-12-27 | work | `go build -o kinoview .` | exit 0 |
| start | 2026-12-27 | work | `make qa` | exit 0, 25 dupl clone groups |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 engine tests passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go build -o kinoview .` (pass 1) | exit 0 |
| end | 2026-12-27 | work | `make qa` (pass 1) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.2% cover |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` (pass 1) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` (pass 1) | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go build -o kinoview .` (pass 2) | exit 0 |
| end | 2026-12-27 | work | `make qa` (pass 2) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.2% cover |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` (pass 2) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2) | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go test ./internal/series -count=1` | exit 0, contract suite green, both end passes identical |
| fix-start | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| fix-end | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands; `go test ./internal/series -run TestExtractor -race -count=3 -shuffle=on -timeout=120s` | all pass |

V1-03 closed by a documentation edit only; no interface or code change.

Andon: none.

Surprises:

- The decode command, the span plans and the probe are `internal/series/extract.go`; the contract suite (every `Test cases` row) is `extract_contract_test.go` and the real-runner unit tests are `extract_test.go`. No phase 1 file changed; the phase uses only `series.Params` (`SampleRate`, `NiceLevel`) and `series.Window`.
- The fake decoder serves a virtual file whose sample `n` is `int16(n)`, sliced by the `-ss`/`-t` args it receives, so a span's samples prove its absolute offset and that no sample repeated; the offset-only case caps the served stream at one second, which took `internal/series` in `make qa` from 20 s down to 8-11 s against the unedited 30 s package timeout.
- Only a window whose sides are both exactly zero decodes the whole file, the rule `Params.ScanMode` uses; a negative head or tail clamps to zero seconds of audio on that side (a negative-only window decodes nothing) instead of widening to a full scan. A zero probe duration returns no spans and no error before any decode runs.
- The phase's `Human required` row stays open: its pre-agent step needs phases 2 to 5 green, so the scan-calibration handoff is not reached here; the phase is recorded Complete with the automated suite green.

## Review findings

### Review 2, 2026-12-27

Round 2 (highest R round in the README is R1). Prior findings on this node:
V1-03 resolved — the `Consumes:` line now reads `series.Params`, `series.Window`
(phase 1), both consumed by `Extract` (`SampleRate`, `NiceLevel`, `HeadSec`,
`TailSec`). No prior `R` finding on node 2; R1-01..R1-04 belong to node 1.

Gates run twice in one session, both passes identical and unedited:
`go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok,
staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, `internal/series`
91.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0;
`engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0.
Every `Test cases` row ran by name: `go test ./internal/series -run
'TestExtractor|TestDefaultRunner|TestNewExtractor'` 13/13 ok, and
`-race -count=3 -shuffle=on` ok.

Findings:

- **R2-01** (minor, fix) `internal/series/extract.go:219` vs
  `internal/series/identity.go:128-133`: `spanPlans` treats a negative
  `HeadSec`/`TailSec` as zero (`<= 0`), so `Window{HeadSec: -5}` returns the
  whole file as one span, while `Params.ScanMode` compares with `== 0` and
  reports `headtail`. Failure scenario: a caller builds `Params` with a
  negative window side (reachable — `Params` is a public struct handed to
  phases 3-5); the digest records scan mode `headtail` (S7) while `Extract`
  decodes the entire file, and clause `extractor.extract.2` ("a non-zero Window
  decodes the first HeadSec seconds and the last TailSec seconds") is violated
  by a whole-file decode. The phase's Surprises note claims the rule "matches
  Params.ScanMode's 'both zero is full' rule", which it does not.
  - [x] clamp negative window sides consistently in `spanPlans` and
    `Params.ScanMode` (or reject a negative window at the seam) and add a
    contract subtest for a negative window naming `extractor.extract.2`.
- **R2-02** (minor, fix) `AGENTS.md:86-89`: the Package Map entry for
  `internal/series` lists only `group.go`, `identity.go`, `digest.go` and
  describes the package as "Series identity"; the `extract.go` audio seam
  (`AudioSpan`, `CommandRunner`, `Extractor`, `NewExtractor`) this phase added
  is not recorded, so the tracked doc describing the package's shape was not
  updated in the phase that changed it.
  - [x] add `extract.go` to the `internal/series` Package Map block and widen
    the package comment to mention audio extraction.

Resolved (fix, 2026-12-27), signed clauses unchanged:
R2-01 — `spanPlans` decodes the whole file only for a window whose sides are
both exactly zero (the `Params.ScanMode` rule) and clamps a negative side to
zero seconds, so `Window{HeadSec: -5}` yields no span and
`Window{HeadSec: -5, TailSec: 4}` yields only the tail; the new
`TestExtractorContract_NegativeWindow` names `extractor.extract.2` and pins
`ScanMode` to `headtail`. R2-02 — `AGENTS.md` lists `extract.go` under
`internal/series` and widens the package comment to the audio seam.

Verified-good notes:

- Interface matches the phase's `Interface` block token-for-token after gofumpt
  comment-block formatting; only the declared public members are exposed
  (`AudioSpan`, `CommandRunner`, `Extractor`, `ExtractorOption`, `WithRunner`,
  `NewExtractor`); the rest is unexported helpers.
- `extractor.extract.1` traced: `decodeArgs` emits `-n <NiceLevel> ffmpeg` and
  `-i <path> … -vn -ar <SampleRate> -ac 1 -f s16le -`, so no output path exists;
  both `SampleRate` and `NiceLevel` come from `Params` (no hard-coded 8000/19).
- `extractor.extract.2`/`.3` traced through `spanPlans`: full scan (`{}`), head
  only, tail only, tail longer than the file, full containment (one span, whole
  file) and short file (one span) all hold; when `duration-TailSec < headEnd <
  duration` the tail plan starts at `headEnd` (the deduplicated overlap), so no
  sample repeats and its `StartSec` is the absolute media time. That partial
  overlap branch is correct but not exercised by any test case — worth a subtest
  in a later phase if the window parameters change.
- `extractor.extract.4` traced on both failure paths: a cancelled context beats
  `readErr`/`closeErr`/`waitErr` inside `decodeFailure`, `Extract` returns
  `nil, err` (no partial spans) and the child is reaped (`wait` is called on
  every path after a successful `Pipe`, and the cancel test asserts it).
- `extractor.extract.5`/`.6` traced: `pcmSamples` slices `len(raw)/2` (a trailing
  half sample is dropped), and any probe or decode failure returns `nil` spans;
  a zero (or negative) probe duration returns no spans and no error before any
  decode runs.
- `commandrunner.pipe.1`/`output.1` traced: stderr is an `os/exec`-owned copy
  goroutine drained before `Wait` returns, so 200 KB of stderr neither blocks nor
  is lost, and the stderr text reaches the returned error through
  `commandFailure`; `exec.CommandContext` cancels the child. `Pipe` is 92.3%
  covered — only the `StdoutPipe` error branch (line 266) is unexercised.
- `extractor` holds no mutable state, so one instance serves concurrent
  episodes (R2); every path stays local with no network or model call.
- Acceptance rows 1-9, all 13 `Test cases` rows and all five `Error management`
  rows match a live test of the same name; clause IDs are named in the subtest
  names (`extractor.extract.1`-`.6`, `commandrunner.output.1`,
  `commandrunner.pipe.1`, `withrunner.1`, `newextractor.1`).
- Caveat for the open `Human required` row: the automated suite drives the
  decoder through a fake runner, so real 8 kHz ffmpeg decoding, accurate seek
  between the head and tail decodes and their sample alignment are only proven
  by the README scan calibration; the row is correctly left open because its
  pre-agent step requires phases 2-5 green.
