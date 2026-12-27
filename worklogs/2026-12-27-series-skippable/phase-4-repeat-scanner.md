# Phase 4 — Repeat scanner

**Parent:** series · **Class:** contract · [README](README.md)

## Goal

Find the intervals two or more episodes of a scan unit share: nominate offsets by anchor votes, verify runs by cosine at those offsets only, and cluster the matches into candidates.

## Interface

Written to `internal/series/scan.go`.

```go
package series

// CandidateSegment is one episode's interval of a repeated interval, in
// absolute media seconds.
type CandidateSegment struct {
	ItemID   string  `json:"itemId"`
	StartSec float64 `json:"startSec"`
	EndSec   float64 `json:"endSec"`
}

// Candidate is an interval the scanner found repeated in two or more episodes
// of one scan unit. It proves signal repetition, not skippability. (R6)
type Candidate struct {
	Support  int                `json:"support"`
	Score    float64            `json:"score"`
	Segments []CandidateSegment `json:"segments"` // ordered by ItemID
}

// Scanner finds the repeated intervals of one scan unit's episodes. It is
// pure, deterministic and independent of input order. (S3)
type Scanner interface {
	// Scan returns the candidates of the given fingerprints.
	//  (scanner.scan.1) Offsets are nominated by anchor votes: every
	//  non-silent frame of every episode pair (A, B) votes for j-i for the
	//  exact 16-bit sign key of a B frame and for each one-bit flip of a
	//  component whose absolute value is under ProbeMargin; a key occurring
	//  more than MaxKeyOccurrences times in B contributes no votes; local
	//  peaks at least PeakRadiusFrames apart with at least MinVotes votes are
	//  kept, at most MaxPeaks per pair. (S4)
	//  (scanner.scan.2) A nominated offset is verified by cosine at those
	//  offsets only: a frame matches when the best cosine over the +-1 frame
	//  alignment is at least MinCosine and neither frame is silent; contiguous
	//  runs allow MaxGapFrames gap frames, which extend neither the boundaries
	//  nor the duration or the score, and a run of at least MinDurationSec
	//  yields a match scored by the mean matched cosine. (S4)
	//  (scanner.scan.3) Matches are clustered across episodes and within one
	//  episode (two same-episode intervals link when their overlap is at least
	//  SameEpisodeOverlap of the shorter); a cluster of at least MinSupport
	//  distinct episodes yields one candidate whose segments are the merged
	//  overlapping intervals of each episode. (S4, R6)
	//  (scanner.scan.4) Candidates are ordered by Support then Score
	//  descending, ties broken by the first segment's ItemID then StartSec, and
	//  at most MaxCandidates are returned. (S3)
	//  (scanner.scan.5) The result is identical for equal input and independent
	//  of the order of the input fingerprints: no randomness, wall-clock time
	//  or map iteration order reaches it. (S3)
	//  (scanner.scan.6) The scanner assigns no kind and drops no candidate for
	//  being short: whether a repeat is skippable is the skipper's decision.
	//  (R6)
	Scan(fingerprints []Fingerprint) []Candidate
}

// NewScanner returns a Scanner that reads every threshold from params.
//  (newscanner.1) The same Params value always yields the same candidates.
//  (S3)
func NewScanner(params Params) Scanner
```

Consumes: `series.Params` (phase 1); `series.Fingerprint` (phase 3).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                        | Proof                                |
| --- | -------------------------------------------------------------------------------- | ----------------------------- | ------------------------------------ |
| 1   | A repeat shared by four episodes yields one candidate with support 4              | scanner.scan.1, scanner.scan.3 | `TestScannerContract_Support`       |
| 2   | The candidate's segments hold the merged interval of each episode                 | scanner.scan.3                | `TestScannerContract_Support`        |
| 3   | A run shorter than `MinDurationSec` yields nothing, one at the threshold does     | scanner.scan.2                | `TestScannerContract_MinDuration`    |
| 4   | A single gap frame does not split a run and does not extend it                    | scanner.scan.2                | `TestScannerContract_GapFrames`      |
| 5   | Keys above the occurrence cap and probes outside the margin cast no votes         | scanner.scan.1                | `TestScannerContract_VoteCaps`       |
| 6   | At most `MaxPeaks` offsets per pair are verified                                  | scanner.scan.1                | `TestScannerContract_PeakCap`        |
| 7   | Same-episode intervals overlapping by half merge; less than half do not           | scanner.scan.3                | `TestScannerContract_SameEpisodeLink` |
| 8   | Candidates are sorted and capped                                                   | scanner.scan.4                | `TestScannerContract_OrderAndCap`    |
| 9   | Shuffling the input fingerprints does not change the output                       | scanner.scan.5, S3            | `TestScannerContract_OrderIndependent` |
| 10  | A short repeat with support 2 is returned; the scanner assigns no kind             | scanner.scan.6, R6            | `TestScannerContract_ShortRepeat`    |
| 11  | Gates are green at phase start and twice at phase end                             | —                             | `make qa` and the five gate commands |

## Test cases

| Test                                     | Level          | Proves              | Given                                                                   | Then                                                                     | Must not                                          |
| ---------------------------------------- | -------------- | ------------------- | ----------------------------------------------------------------------- | ------------------------------------------------------------------------ | ------------------------------------------------- |
| `TestScannerContract_Support`            | contract suite | scanner.scan.1, scanner.scan.3 | four fingerprints sharing one 12 s vector run at offsets 0, 120, 40, 200 frames | one candidate, Support 4, four segments ordered by ItemID, Score ≥ 0.90 | emit four pairwise candidates                     |
| `TestScannerContract_MinDuration`        | contract suite | scanner.scan.2      | a shared run of 10 frames (2.5 s) and one of 12 frames (3.0 s)          | the 10-frame run yields nothing, the 12-frame run a match                | count the gap frames towards the duration         |
| `TestScannerContract_GapFrames`          | contract suite | scanner.scan.2      | a 14-frame run with one mismatching frame in the middle                 | one match whose interval starts at the first and ends after the last matched frame | split it, or extend the interval over the gap |
| `TestScannerContract_VoteCaps`           | contract suite | scanner.scan.1      | B holding 17 copies of one anchor key; a frame whose component is 0.01 and one at 0.09 from zero | the 17-copy key votes nothing; only the 0.01 component probes a one-bit flip | vote on a key over the cap, or probe outside the margin |
| `TestScannerContract_PeakCap`            | contract suite | scanner.scan.1      | ten distinct shared runs in one pair, MaxCandidates 20                  | at most 8 candidates from that pair                                      | verify every offset                              |
| `TestScannerContract_SameEpisodeLink`    | contract suite | scanner.scan.3      | episode A with two intervals overlapping by 60%, and another pair at 40% | the 60% pair merges into one segment, the 40% pair stays two             | merge by containment only                        |
| `TestScannerContract_OrderAndCap`        | contract suite | scanner.scan.4      | 25 candidates of differing support and score                             | 20 returned, support then score descending, ties by ItemID then StartSec | order by discovery                               |
| `TestScannerContract_OrderIndependent`   | contract suite | scanner.scan.5, S3  | the same fingerprints in reverse and in two other permutations           | three byte-identical results                                             | depend on pair enumeration order                 |
| `TestScannerContract_Deterministic`      | contract suite | scanner.scan.5, S3  | one input scanned twice through fresh instances                          | equal results                                                            | use time or randomness                           |
| `TestScannerContract_ShortRepeat`        | contract suite | scanner.scan.6, R6  | a 15-frame repeat shared by two episodes                                | the candidate is returned with Support 2 and no kind                     | drop it or label it                              |
| `TestScannerContract_SilentFrames`       | contract suite | scanner.scan.2      | identical silent frames aligned at an offset                            | no match                                                                 | match silent frames                              |
| `TestScannerContract_MinSupport`         | contract suite | scanner.scan.3      | a run repeated inside one episode only                                  | no candidate                                                             | count one episode as support 2                   |
| `TestScannerContract_Score`              | contract suite | scanner.scan.2      | a shared run whose frames sit at cosine 0.95 and 0.85 against the threshold | the run splits at the 0.85 frame and the score is the mean of the matched cosines | average the mismatching frame into the score |
| `TestScannerContract_FewFingerprints`    | contract suite | scanner.scan.3      | one fingerprint and an empty input                                      | no candidates, no panic                                                  | index the first two entries blindly             |
| `TestNewScanner_Thresholds`              | unit           | newscanner.1, S3    | params with MinCosine 0.90 and with 1.01                                 | the first finds the repeat, the second does not                          | ignore params                                    |

## Error management

| Failure                                | Expected outcome                                        | Test                                 |
| -------------------------------------- | ------------------------------------------------------- | ------------------------------------ |
| Fewer than two fingerprints            | no candidates, no error                                 | `TestScannerContract_FewFingerprints` |
| A fingerprint with no frames           | contributes no votes, no panic                          | `TestScannerContract_SilentFrames`   |
| Only silent frames in every episode    | no candidates                                           | `TestScannerContract_SilentFrames`   |
| A frame vector of zero length          | the cosine is 0 for that frame, never NaN               | `TestScannerContract_Score`          |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Scan calibration record for one real season (certifies series)   | After the gates are green: the nominated candidates of one real season are compared against the known intro, recap and credits boundaries. | Phase 2 to 5 green on `make qa`.                       | Human runs the scan calibration of the README Validation policy and records misses and false positives as findings; any parameter change needs a README amendment and sign-off. |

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
| end | 2026-12-27 | work  | `make qa` (pass 1) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.2% cover |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` (pass 1) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` (pass 1) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` (pass 1) | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `go build -o kinoview .` (pass 2) | exit 0 |
| end | 2026-12-27 | work  | `make qa` (pass 2) | exit 0, 24 packages ok, 25 dupl clone groups, `internal/series` 91.2% cover |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/cues.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/engine.test.js` (pass 2) | exit 0, 40/40 engine tests passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/splash.test.js` (pass 2) | exit 0, all assertions passed |
| end | 2026-12-27 | work  | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2) | exit 0, lab smoke ok |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestScannerContract_\|TestNewScanner_\|TestScanner_ZeroParams' -v -count=1` | exit 0, 17/17 contract and unit tests by name |
| end | 2026-12-27 | work  | `go test ./internal/series -run 'TestScanner\|TestNewScanner' -race -count=3 -shuffle=on -timeout=120s` | exit 0, both end passes identical |
| fix-start | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands | all pass |
| fix-end | 2026-12-27 | fix | `go build -o kinoview .`; `make qa`; the four node gate commands; `go test ./internal/series -run 'TestScannerContract_\|TestNewScanner_\|TestScanner_ZeroParams' -v -count=1`; `go test ./internal/series -run 'TestScanner\|TestNewScanner' -race -count=3 -shuffle=on -timeout=120s` | all pass, `internal/series` 91.7% cover, 17/17 contract and unit tests by name |

R4-01 closed in `internal/series/scan.go` and `internal/series/scan_contract_test.go`: `frameMatch` skips `Silent` frames inside the `AlignToleranceFrames` loop so the compared pair is guarded rather than the nominal `b[j]`, and `TestScannerContract_SilentFrames` gained a `scanner.scan.2` subtest where a silent frame carrying the matching vector sits at the ±1 alignment; no interface or signed-clause change.

Andon: none.

Surprises:

- `internal/series/scan.go` holds the interface verbatim plus the unexported implementation; the contract suite is `scan_contract_test.go` with the `NewScanner` unit tests in `scan_test.go`. No phase 1-3 file changed: the scanner reads only `series.Params` and `series.Fingerprint`.
- The 16-bit anchor key is built over the frame vector's first 16 components (a component >= 0 sets its bit, a negative one clears it) and a component under `ProbeMargin` also votes for the key with that bit flipped; a zero-length vector yields cosine 0, never NaN.
- Candidate score is the mean of its matches' scores (each match the mean of its matched cosines), summed in match order so float rounding cannot reorder output; a candidate holding two same-episode segments keeps both, ordered by ItemID then StartSec.
- The `SameEpisodeOverlap` rule governs both the union-find link and the per-episode segment merge, so two intervals overlapping by 40 % can still link through the other episode while staying two segments; the contract test uses periodic runs so one episode really holds two overlapping intervals.
- `AGENTS.md` Package Map: `scan.go` added to the `internal/series` block and the package comment widened to the repeat scanner; no other package changed.

## Review findings

### Review 4, 2026-12-27

Round 4 (the highest `R` round in the README Findings table is R3). Prior
findings on this node: none — V1-04 belonged to node 3 and no `R` finding has
been filed on node 4 before.

Gates run twice in one session, in different order, unedited; both passes
identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice,
24 packages ok, staticcheck/gofumpt `-l`/vet/`go fix` silent, 25 dupl clone
groups, `internal/series` 91.2% cover, no `series` file in any clone group);
`node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0
(40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `gofmt -l
internal/series` silent; `go vet ./internal/series` clean. Every `Test cases`
row ran by name: `go test ./internal/series -run
'TestScannerContract_|TestNewScanner_|TestScanner_ZeroParams' -v -count=1`
17/17 top-level tests ok, and `go test ./internal/series -run
'TestScanner|TestNewScanner' -race -count=3 -shuffle=on -timeout=120s` ok
(re-run with fresh seeds 2731 and 9157: ok). No test failed or differed
between passes.

Findings:

- **R4-01** (minor, fix) `internal/series/scan.go:345-367`: `frameMatch`
  applies the silence guard to the nominal aligned frame `b[j]` and then takes
  the best cosine over `b[j-1]`, `b[j]`, `b[j+1]`, so the frame that actually
  supplies the cosine is never checked for `Silent`. Clause `scanner.scan.2`
  says a frame matches when the best cosine over the ±1 alignment clears
  `MinCosine` **and neither frame is silent**. Failure scenario (verified
  against the implementation with a throwaway subtest, then removed): `a` holds
  24 non-silent frames of `signVector(2)`; `b` holds, at frames 30..53, a
  non-silent frame on every even index (sign key kept, vector
  `[-0.01, 1, -0.01…]`, cosine 0.287 against `a`) and a
  `Frame{Silent: true, Vector: signVector(2)}` on every odd index. `Scan`
  returns one candidate with `Support: 2` and `Score: 1` — every matched cosine
  comes from a `Silent` frame at the +1 alignment — where the strict reading of
  the clause yields no match and no candidate. The mirror case also holds: with
  a truly silent nominal `b[j]` (nil vector) and the matching content at
  `b[j+1]`, `frameMatch` rejects the frame although the ±1 alignment clears the
  threshold. Real fingerprinter output cannot reach this (`fingerprinter` frame
  emits `Silent: true` with a nil vector, and `cosine` returns 0 for a length
  mismatch), but `Fingerprint` is a public type, `readFingerprint` checks only
  version/ItemID/Size/ModTime/Window, and the contract suite itself builds
  silent frames carrying a vector, so the shape is treated as legal input; a
  non-positive `MinCosine` reaches the nil-vector variant as well.
  - [x] skip `Silent` frames inside the `AlignToleranceFrames` loop in
    `frameMatch` (and guard the compared pair rather than the nominal
    `b[j]`), then add a `scanner.scan.2` subtest where a silent frame carries a
    vector and the run must not match.

Verified-good notes:

- Interface matches the phase's `Interface` block token-for-token after gofumpt
  doc-comment formatting (the one difference is the tab-indented clause block
  on `NewScanner`, the same shape phases 2 and 3 signed off); `internal/series`
  exposes no member beyond the signed blocks — `CandidateSegment`, `Candidate`,
  `Scanner`, `NewScanner` are the whole of phase 4 (`go doc ./internal/series`),
  and `Consumes:` names only `series.Params` (phase 1) and `series.Fingerprint`
  (phase 3), both read here.
- `scanner.scan.1` traced through `matchesOf` → `nominateOffsets` → `keyIndex` /
  `anchorKey` / `probeKeys` / `peaks`: only non-silent frames of either side
  enter the index and cast votes; the cap is tested against the looked-up
  posting list length (`len(postings) > MaxKeyOccurrences`), so 17 copies vote
  nothing and exactly 16 still vote; `probeKeys` emits the exact key plus one
  bit flip per component strictly under `ProbeMargin` (0.01 probes, 0.09 does
  not); the keys of one A frame are distinct and B indexes each frame under one
  exact key, so a single A frame cannot double-vote one posting. Peaks require
  `MinVotes`, are strict on the left neighbour and tie-broken on the right, so a
  plateau yields exactly one peak; `suppressedByAny` keeps peaks at least
  `PeakRadiusFrames` apart, choosing by votes then ascending offset, and the
  kept list is re-sorted ascending (`TestScannerContract_PeakCap` pins the 8
  lowest offsets of 10 equal peaks).
- `scanner.scan.2` traced through `verifyOffset` → `alignedRuns` → `frameMatch`
  → `cosine` (apart from R4-01): `start = max(0, -offset)`, `end = min(len(a),
  len(b)-offset)` keeps every `a[i]`/`b[i+offset]` access in range for negative
  and positive offsets and for empty fingerprints; the gap counter splits only
  at the `MaxGapFrames+1`-th consecutive mismatch, gap frames move neither
  `first` nor `last`, enter neither `total` nor `matched`, and trailing
  mismatches are not appended to the run; the duration test is
  `matched*HopSec + 1e-9 < MinDurationSec`, which is why 11 matched frames over
  a 12-frame span (2.75 s) yield nothing while 12 frames (3.0 s) match
  (`TestScannerContract_MinDuration`); `cosine` returns 0 for an empty vector, a
  length mismatch, a zero norm, NaN or Inf, so no NaN reaches `Score`
  (`TestScannerContract_Score`).
- `scanner.scan.3` traced: each match unions its two intervals, and
  `linkSameEpisode` unions same-episode intervals when
  `overlap + 1e-9 >= SameEpisodeOverlap * shorter` (the sort-and-break on
  `second.start >= first.end` is sound because the indices are start-sorted);
  `union` always attaches the larger root to the smaller, so the component root
  is the minimum index and `components()` (members ascending, roots ascending)
  does not depend on map iteration order; `candidateOf` counts distinct
  `ItemID`s for `Support`, so `Scan([]Fingerprint{a, a})` yields no candidate,
  and emits the per-episode merged intervals ordered by ItemID then StartSec
  (`TestScannerContract_Support`, `TestScannerContract_MinSupport`,
  `TestScannerContract_SameEpisodeLink`). Merging at `SameEpisodeOverlap` for
  both the link and the segment merge is what acceptance row 7 and the
  `TestScannerContract_SameEpisodeLink` row signed.
- `scanner.scan.4` traced: `sortCandidates` orders support desc, score desc,
  first-segment ItemID asc, first-segment StartSec asc (the `len(Segments) == 0`
  arm is unreachable — a component always holds at least one interval), then
  `Scan` trims to `MaxCandidates`; the 25-candidate fixture pins support 4/3/2,
  the 1.0-before-0.95 ordering within support 3, and the `ep-c` tie at
  `StartSec 76` (`TestScannerContract_OrderAndCap`). `MaxCandidates <= 0`
  short-circuits to none (`TestScanner_ZeroParams`).
- `scanner.scan.5`/S3 traced: `sortedFingerprints` copies the input slice and
  orders by a total key (ItemID, Size, ModTime, Version, Window, frame count,
  then every frame field), the pair loop, the union order and the vote
  histogram are then all canonical; the only maps left (`votes`, `byItem`,
  `byRoot`, `matchIndices`) are either sorted before use or summed in sorted
  index order (`meanScore`), and no clock, goroutine or random source is
  touched. `scanner` holds only an immutable `Params`, so one instance serves
  concurrent scans (`-race -count=3` clean). `Scan` never mutates the caller's
  fingerprints.
- `scanner.scan.6`/R6 traced: no kind field exists on `Candidate` or
  `CandidateSegment`, and a 15-frame repeat with support 2 is returned
  (`TestScannerContract_ShortRepeat` asserts the exact JSON key sets).
- Acceptance rows 1-11, all 15 `Test cases` rows and all 4 `Error management`
  rows match a live test of the same name; every clause ID is named in a
  subtest name (`scanner.scan.1`-`.6`, `newscanner.1`). Package coverage 91.2%
  for the phase's tests; the unexercised statements are defensive guards and the
  canonical-order tie-break arms, not clauses.
- No phase 1-3 file was changed: `group.go`, `identity.go`, `digest.go`,
  `extract.go` and `fingerprint.go` are untouched and the scanner reads only
  the declared `Params` thresholds and `Fingerprint` fields (it ignores
  `FingerprintVersion`, `Bands`, `MinRMS`, `SampleRate`, `NiceLevel`,
  `FrameWidth`, `MaxFramesPerRender`). `AGENTS.md:86-95` lists `scan.go` and
  widens the package comment to the repeat scanner — the gap R2-02/R3-01
  closed for the earlier seams is not repeated here.

Caveats for later phases:

- The canonical order's tie-break arms (`Size`, `ModTime`, `Version`, `Window`,
  frame count, frame fields, `scan.go:619-665`) are only 38.5%/44.4% covered:
  every fixture uses distinct ItemIDs. The order-independence claim therefore
  rests on the ItemID primary key in practice; a caller that passes two
  fingerprints of one item (a stale and a fresh cache entry) would exercise
  untested code, so pin it with a subtest if the skipper ever does that.
- The `MaxKeyOccurrences` cap applies to the later-sorted fingerprint of the
  pair (the vote target, `b`), so a key held 17 times in the earlier-sorted
  episode still votes through the other episode's postings. Deterministic
  because the roles are canonical, and matching the README §2 note, but worth
  remembering when reading calibration results.
- `verifyOffset` uses `a.Frames[run.first].AtSec`/`b.Frames[run.first+offset].AtSec`
  for the segment starts (honouring the phase 3 caveat that a frame index is
  not a time across a head/tail joint) while the duration is
  `matched * HopSec`. A run that straddles the head/tail joint of one
  concatenated timeline would therefore have a span covering the undecoded
  middle of an episode; reaching that needs a >3 s aligned match whose frames
  cross the joint in both episodes, which the scan calibration would show.
- `anchorBits` is fixed at 16 as the README parameter row specifies, so a
  `Params.Bands` other than 16 truncates (or pads the key with set bits for) the
  sign pattern instead of tracking the vector length.