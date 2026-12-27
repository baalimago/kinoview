# Phase 3 — Audio fingerprint

**Parent:** series · **Class:** contract · [README](README.md)

## Goal

Turn one episode into a deterministic 4 Hz frame timeline of 16-band unit vectors and RMS values, cached per item at `<cacheDir>/series/fingerprints/<itemId>.json`.

## Interface

Written to `internal/series/fingerprint.go`.

```go
package series

import (
	"context"
	"time"
)

// Frame is one fingerprint frame: the absolute start time of its window, its
// RMS and, for a non-silent frame, its unit 16-band vector. (S2)
type Frame struct {
	AtSec  float64   `json:"atSec"`
	RMS    float64   `json:"rms"`
	Silent bool      `json:"silent,omitempty"`
	Vector []float32 `json:"vector,omitempty"` // Bands entries, unit length; nil when Silent
}

// Fingerprint is one episode's frame timeline plus the file identity it was
// made from. (S2)
type Fingerprint struct {
	ItemID  string    `json:"itemId"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Version int       `json:"version"`
	Window  Window    `json:"window"`
	Frames  []Frame   `json:"frames"`
}

// Fingerprinter turns an episode into its frame timeline. (S2)
type Fingerprinter interface {
	// Ensure returns the fingerprint of ep.
	//  (fingerprinter.ensure.1) Frames start at t=0 and every HopSec while
	//  t+FrameWindowSec is inside the decoded audio. A window whose RMS is
	//  below MinRMS yields a Silent frame with a nil vector; any other window
	//  yields Bands log-spaced band energies over 40-4000 Hz of a Hann window,
	//  mean-centred and scaled to a unit vector. (S2)
	//  (fingerprinter.ensure.2) A frame's AtSec is the absolute media time of
	//  its window start, including frames of a tail span. (S2, S6)
	//  (fingerprinter.ensure.3) A cached fingerprint whose Version, ItemID,
	//  Size, ModTime and Window all equal the request is returned without a
	//  decode: the Extractor is not called. (S2)
	//  (fingerprinter.ensure.4) On a miss the episode is decoded once and the
	//  fingerprint is written to <cacheDir>/series/fingerprints/<itemId>.json
	//  through a temporary file and a rename, so a reader never sees a partial
	//  file. (S2)
	//  (fingerprinter.ensure.5) When the decode fails, the previously cached
	//  file is left byte-identical and the error is returned. (S2)
	//  (fingerprinter.ensure.6) Two calls for one episode file return identical
	//  frames: no wall-clock time, no map order and no randomness enters them.
	//  (R2)
	//  (fingerprinter.ensure.7) The returned fingerprint carries the request's
	//  Version, ItemID, Size, ModTime and Window. (S2)
	Ensure(ctx context.Context, ep Episode) (Fingerprint, error)
}

// NewFingerprinter returns a Fingerprinter that decodes with ext and caches
// under cacheDir; params supply the version, window, hop, bands, min RMS and
// sample rate.
//  (newfingerprinter.1) A blank cacheDir is an error; a missing cache
//  directory is created on the first write. (S2)
func NewFingerprinter(ext Extractor, params Params, cacheDir string) (Fingerprinter, error)
```

Consumes: `series.Extractor` (phase 2); `series.Params`, `series.Window`, `series.Episode` types (phase 1).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                                        | Proof                                 |
| --- | -------------------------------------------------------------------------------- | --------------------------------------------- | ------------------------------------- |
| 1   | Frames sit every 0.25 s, start at 0 and never overflow the decoded audio          | fingerprinter.ensure.1                        | `TestFingerprinterContract_FrameGrid` |
| 2   | A window below min RMS is silent with no vector; a louder one is a unit vector    | fingerprinter.ensure.1                        | `TestFingerprinterContract_Silence`   |
| 3   | A cached fingerprint with the same version, id, size, mtime and window costs no decode | fingerprinter.ensure.3, S2              | `TestFingerprinterContract_CacheHit`  |
| 4   | Any of those five changing forces a new decode                                    | fingerprinter.ensure.3, fingerprinter.ensure.7, S2 | `TestFingerprinterContract_CacheMiss` |
| 5   | The cache is written atomically and a failed decode leaves the old file intact    | fingerprinter.ensure.4, fingerprinter.ensure.5, S2 | `TestFingerprinterContract_AtomicWrite` |
| 6   | Tail-span frames carry absolute media times                                        | fingerprinter.ensure.2, S6                    | `TestFingerprinterContract_TailTimestamps` |
| 7   | Two runs over one file return identical frames                                     | fingerprinter.ensure.6, R2                    | `TestFingerprinterContract_Deterministic` |
| 8   | Gates are green at phase start and twice at phase end                             | —                                             | `make qa` and the five gate commands  |

## Test cases

| Test                                          | Level          | Proves                                  | Given                                                          | Then                                                                 | Must not                                     |
| --------------------------------------------- | -------------- | --------------------------------------- | -------------------------------------------------------------- | -------------------------------------------------------------------- | -------------------------------------------- |
| `TestFingerprinterContract_FrameGrid`         | contract suite | fingerprinter.ensure.1                  | a fake extractor returning 3 s of a 440 Hz tone at 8 kHz       | 11 frames at 0.00, 0.25 … 2.50; the last window ends at 3.00 s        | emit a frame whose window runs past the audio |
| `TestFingerprinterContract_Silence`           | contract suite | fingerprinter.ensure.1                  | a silent span and a 440 Hz span                               | silent frames carry `Silent` and a nil vector; the tone frame a 16-entry unit vector | divide by zero on a flat spectrum |
| `TestFingerprinterContract_BandLayout`        | contract suite | fingerprinter.ensure.1                  | a 100 Hz tone and a 3000 Hz tone                              | the band index of the peak differs, both inside 0..15                 | use linear bands or a different band count   |
| `TestFingerprinterContract_CacheHit`          | contract suite | fingerprinter.ensure.3, S2              | Ensure twice for one cached episode                            | the second call makes zero extractor calls and returns equal frames   | decode twice                                 |
| `TestFingerprinterContract_CacheMiss`         | contract suite | fingerprinter.ensure.3, fingerprinter.ensure.7 | one of version, item id, size, mtime, window changed per case | the extractor is called once and the result carries the new identity  | reuse a fingerprint made for another file   |
| `TestFingerprinterContract_AtomicWrite`       | contract suite | fingerprinter.ensure.4, fingerprinter.ensure.5 | one good Ensure, then a failing decode                         | a second Ensure returns the first fingerprint from cache; no temp file left behind | truncate or delete the old cache file        |
| `TestFingerprinterContract_CorruptCache`      | contract suite | fingerprinter.ensure.4, S2              | a cache file truncated to half its bytes                       | the episode is decoded and the file replaced atomically               | return the corrupt content as a fingerprint  |
| `TestFingerprinterContract_TailTimestamps`    | contract suite | fingerprinter.ensure.2, S6              | head 4 s, tail 4 s of a 100 s file                            | the tail frames start at 96.00 s, not 0                               | restart the timeline at 0 for the tail span  |
| `TestFingerprinterContract_Deterministic`     | contract suite | fingerprinter.ensure.6, R2              | the same file fingerprinted twice through fresh instances      | byte-identical frames and a byte-identical cache file                 | depend on time, address or map order         |
| `TestNewFingerprinter_BlankCacheDir`          | unit           | newfingerprinter.1                      | an empty cacheDir                                              | an error naming cacheDir                                              | fall back to the working directory           |

## Error management

| Failure                                    | Expected outcome                                                     | Test                                   |
| ------------------------------------------ | -------------------------------------------------------------------- | -------------------------------------- |
| Extractor fails on a cache miss            | error returned, previous cache file byte-identical                    | `TestFingerprinterContract_AtomicWrite` |
| Cached file is corrupt JSON                | treated as a miss; the episode is decoded and the file replaced        | `TestFingerprinterContract_CorruptCache` |
| cacheDir empty                             | `NewFingerprinter` returns an error naming cacheDir                   | `TestNewFingerprinter_BlankCacheDir`   |

## Golden diff

None.

## Removes

None.

## Local facts

- The cache entry records the decode `Window` beside S2's four identity fields: a head/tail fingerprint and a full-scan fingerprint of one file are different artifacts, so a window mismatch is a cache miss.

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Scan calibration record for one real season (certifies series)   | After the gates are green: the real fingerprint of a real episode, and the wall-clock cost of one full-season fingerprint pass, are measured here. | Phase 2 to 5 implemented and green on `make qa`.       | Human runs the scan calibration of the README Validation policy and records the timing; any parameter change needs a README amendment and sign-off. |

## Implementation notes

| Event     | Date       | Actor | Gates                                                          | Result   |
| --------- | ---------- | ----- | -------------------------------------------------------------- | -------- |
| fix-start | 2026-12-27 | fix   | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| fix-end   | 2026-12-27 | fix   | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| start | 2026-12-27 | work | `go build -o kinoview .` | exit 0 |
| start | 2026-12-27 | work | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 engine tests passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| start | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go build -o kinoview .` (pass 1) | exit 0 |
| end | 2026-12-27 | work | `make qa` (pass 1) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.0% cover |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` (pass 1) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` (pass 1) | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go build -o kinoview .` (pass 2) | exit 0 |
| end | 2026-12-27 | work | `make qa` (pass 2) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.0% cover |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/cues.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/engine.test.js` (pass 2) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/splash.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2) | exit 0, lab smoke ok |
| end | 2026-12-27 | work | `go test ./internal/series -run 'TestFingerprinterContract_\|TestNewFingerprinter_BlankCacheDir' -v -count=1` | exit 0, 10/10 contract and unit tests by name |
| end | 2026-12-27 | work | `go test ./internal/series -run 'TestFingerprinter\|TestNewFingerprinter' -race -count=3 -shuffle=on -timeout=300s` | exit 0, both end passes identical |
| fix-start | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| fix-end | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |

V1-04 closed by a documentation edit only; no interface or code change.
R3-01 closed by a documentation edit only (`AGENTS.md`): `fingerprint.go` added to the `internal/series` Package Map block (`Frame`, `Fingerprint`, `Fingerprinter`, `NewFingerprinter`) and the package comment widened to audio fingerprinting; no interface or code change.

Andon: none.

Surprises:

- `internal/series/fingerprint.go` holds the interface verbatim plus the unexported implementation; the contract suite is `fingerprint_contract_test.go` with the `NewFingerprinter` unit tests in `fingerprint_test.go`. No phase 1 or 2 file changed: the phase reads only `series.Extractor`, `series.Params`, `series.Window`, `series.Episode` and `series.AudioSpan`.
- The band analysis zero-pads the 4000-sample 0.5 s window to a 4096-point radix-2 FFT (no third-party dependency) and floors each band energy at 1e-12 before the log. A flat spectrum (a constant DC window) has no direction, so it yields `Bands` zeros instead of a division by zero; a real tone always normalises to a unit vector.
- One end-gate attempt failed before the recorded passes: `internal/media/storage` (`Test_streamMkvToMp4_withSeek`, a real ffmpeg stream) and `internal/series` both hit the unedited 30 s package timeout under host load 10-18 on 8 cores. No fixed sleep was involved, so nothing was replaced with polling; the fingerprint tests were made cheaper instead - the cache-behaviour cases use a 1 s tone where the frame count is not what they prove, and one layout reuses its FFT scratch buffer and twiddle table across the frames of an `Ensure`. The two recorded end passes were green and identical.
- `AGENTS.md` Package Map still lists `internal/series` without `fingerprint.go`; `AGENTS.md` is outside this phase's allowed edits, so the phase leaves the map untouched for a review finding or fix.
- The phase's `Human required` row stays open: its pre-agent step needs phases 2 to 5 green, so the scan-calibration handoff is not reached here; the phase is recorded Complete with the automated suite green.

## Review findings

### Review 3, 2026-12-27

Round 3 (the highest `R` round in the README Findings table is R2). Prior
findings on this node: V1-04 resolved — the `Consumes:` line now reads
`series.Extractor` (phase 2) and `series.Params`, `series.Window`,
`series.Episode` (phase 1), every one of them read by `NewFingerprinter`,
`identity`, `cachePath` and `framesOf`. No prior `R` finding on node 3.

Gates run twice in one session, in different order, unedited; both passes
identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice,
24 packages ok, staticcheck/gofumpt `-l` silent, vet clean, `go fix` clean,
25 dupl clone groups, `internal/series` 91.0% cover; `internal/media` coverage
wobbled 84.7% → 84.5% between passes, every test green in both);
`node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0
(40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `gofumpt -w` left the
tree unchanged (`git status` identical before and after). Every `Test cases`
row ran by name: `go test ./internal/series -run
'TestFingerprinterContract_|TestNewFingerprinter_BlankCacheDir' -v -count=1`
10/10 ok, and `go test ./internal/series -run
'TestFingerprinter|TestNewFingerprinter' -race -count=3 -shuffle=on
-timeout=300s` ok. Host load was 14-15 on 8 cores throughout; no test failed
or differed.

Findings:

- **R3-01** (minor, fix) `AGENTS.md:86-91`: the Package Map block for
  `internal/series` lists `group.go`, `identity.go`, `digest.go` and
  `extract.go` and describes the package as "Series identity and audio
  extraction"; the `fingerprint.go` seam this phase added (`Frame`,
  `Fingerprint`, `Fingerprinter`, `NewFingerprinter`) is missing from the
  tracked map — the same documentation gap R2-02 closed for `extract.go`, and
  the phase's Surprises note records it left open for review.
  - [x] add `fingerprint.go` to the `internal/series` Package Map block and
    widen the package comment to mention audio fingerprinting.

Verified-good notes:

- Interface matches the phase's `Interface` block token-for-token after
  gofumpt doc-comment formatting (the one difference is the tab-indented
  clause block on `NewFingerprinter`, the same shape phase 2 signed off);
  `internal/series` exposes no public member beyond the three interface blocks'
  declarations (`Frame`, `Fingerprint`, `Fingerprinter`, `NewFingerprinter`
  new here; `AudioSpan`, `CommandRunner`, `Extractor`, `ExtractorOption`,
  `WithRunner`, `NewExtractor` from phase 2; `Window`, `Episode`, `ScanUnit`,
  `Params`, `Group`, `DefaultParams`, `Digest`, `NewGroup` from phase 1).
- `fingerprinter.ensure.1` traced through `frameLayout.frames`: the loop breaks
  on `offset+FrameWindowSec > duration+frameTimeEpsilon` and, independently, on
  `start+windowLen > len(span.PCM)`, so no frame's window can pass the decoded
  audio even if the float comparison lets a boundary case through; a zero hop,
  window or sample rate returns no frames instead of looping or panicking.
  `rmsOf` reads samples as `[-1, 1)`, the `rms < MinRMS` branch emits
  `Frame{Silent: true}` with a nil vector, and every other window goes through
  `bandEnergies` (Hann, 4096-point FFT, 16 geometric edges 40-4000 Hz) →
  `meanCentredLogs` → `unitVector`.
- `fingerprinter.ensure.2` traced: `frames` stamps `span.StartSec+offset`, so
  head frames start at 0 and tail frames carry the extractor's absolute media
  time; `TestFingerprinterContract_TailTimestamps` pins 96.00 s and 99.50 s.
- `fingerprinter.ensure.3` traced on all five miss paths and the hit path:
  `readFingerprint` treats a read error, invalid JSON and any `sameIdentity`
  mismatch (Version, ItemID, Size, `ModTime.Equal`, Window) as a miss and never
  as an error, and `Ensure` calls `fingerprint` (and therefore the Extractor)
  only after a miss; `TestFingerprinterContract_CacheHit` proves a fresh
  instance serves the file with zero extractor calls.
- `fingerprinter.ensure.4`/`.5` traced on every branch of `writeFingerprint`:
  `MkdirAll` first, `CreateTemp` in the target directory, `writeAndClose`
  (closing on the write-error branch too), then `Rename`; both failure branches
  remove the temp file before returning, and a decode failure returns before
  any file is touched, so the previous cache file stays byte-identical
  (`TestFingerprinterContract_AtomicWrite` compares the bytes and the directory
  listing; `TestFingerprinterContract_CorruptCache` proves the truncated file
  is replaced by rename with no temp file left behind). A cache-write failure
  returns the error with no frames rather than a fingerprint that was never
  cached (`TestFingerprinter_CacheWriteFailure`).
- `fingerprinter.ensure.6`/R2 traced: no clock, map iteration, goroutine or
  random source reaches the frames; the FFT reads a fixed twiddle table built
  from `fftSize`; `frameLayout` is created per `Ensure` (its scratch buffer and
  twiddle table are reused only across the frames of that one call), so the
  fingerprinter holds no mutable state and one instance serves concurrent
  episodes. `TestFingerprinterContract_Deterministic` compares frames and cache
  bytes across two fresh instances.
- `fingerprinter.ensure.7` traced: the returned header is built from the request
  (`identity`) before the frames exist and is returned on both the decode and
  the cache-hit path; `TestFingerprinterContract_CacheMiss` checks all five
  fields for each of the five change cases.
- `newfingerprinter.1` traced: a blank or whitespace-only `cacheDir` is an
  error naming `cacheDir` with a nil Fingerprinter, and the cache directory is
  created lazily on the first write (`TestFingerprinter_CreatesCacheDir`).
- Acceptance rows 1-8, all ten `Test cases` rows and all three
  `Error management` rows match a live test of the same name; every clause ID
  is named in a subtest name (`fingerprinter.ensure.1`-`.7`,
  `newfingerprinter.1`). Package coverage 91.0%; the unexercised statements are
  the cache write/rename error branches and defensive guards, not clauses.
- No phase 1 or 2 file was changed: `identity.go`, `group.go`, `digest.go` and
  `extract.go` keep their phase 1/2 content and only the declared members are
  read.

Caveats for later phases:

- The signed cache identity is Version, ItemID, Size, ModTime and Window only.
  `HopSec`, `FrameWindowSec`, `Bands`, `MinRMS` and `SampleRate` are not part of
  it, so changing one of them without bumping `FingerprintVersion` makes
  `Ensure` serve a timeline built with the old layout (the S7 digest does
  change, so the skipper would re-analyze over a stale fingerprint). Any
  parameter change needs both the README amendment and a version bump.
- `Fingerprint.Frames` is a dense concatenation of the spans, so frame index
  distance is not time distance across a head/tail boundary; the scanner must
  derive segment times from `Frame.AtSec`, never from `index * HopSec`.
- `cachePath` joins `Episode.ID` into the file name unsanitised: an item id
  containing a path separator would place the cache file outside
  `<cacheDir>/series/fingerprints`. Item ids come from repository ingest and are
  currently safe; a guard belongs here if ingest ever widens them.
- A non-silent flat spectrum yields `Bands` zeros rather than a unit vector
  (documented; no division by zero), and `bandEdges` caps the top edge at
  Nyquist, so a non-8000 Hz sample rate narrows the bands below 4000 Hz.

The `Human required` row stays open as recorded: its pre-agent step needs
phases 2 to 5 green, so the README scan calibration (real 8 kHz decode of a
real episode and the cost of one full-season fingerprint pass) is not reached
here.