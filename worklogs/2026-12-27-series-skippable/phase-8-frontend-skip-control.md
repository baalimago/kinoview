# Phase 8 — Frontend skip control

**Parent:** skippable · **Class:** contract · [README](README.md)

## Goal

The player's skip button: one button, visible only inside a served segment, labelled by the segment's kind, seeking to the segment's end only on click.

## Interface

Written to `cmd/serve/frontend/skippable.js` (the DOM-independent control, loadable in Node and in the browser), `cmd/serve/frontend/index.html` (the button) and `cmd/serve/frontend/index.js` (three entry points, five one-line calls).

```js
// cmd/serve/frontend/skippable.js — plain script, no framework. Exported as
// module.exports for the headless test and as window.* for the player.

// findSkippable returns the segment whose half-open interval contains time.
//  (skippable.find.1) A segment matches when startSec <= time < endSec, so a
//  time at a segment's end belongs to the next segment or to none; no match
//  returns null. (K4)
function findSkippable(segments, time) {}

// skippableLabel returns the button label of a kind.
//  (skippable.label.1) recap → "Skip recap", intro → "Skip intro",
//  credits → "Skip credits", preview → "Skip preview", bumper → "Skip bumper";
//  other, an unknown kind and a missing kind → "Skip". (K5)
function skippableLabel(kind) {}

// createSkipControl builds the player's skip control over the player's own
// pieces, so the whole of it runs headless.
//   deps = {
//     button:        element with setText(text) and setVisible(bool),
//     currentTime:   function () -> seconds,
//     fetchSegments: function (itemId, done) with done(err, json) — one GET
//                    /gallery/skippable/<itemId>,
//     seekTo:        function (sec),
//   }
// Returns { load(itemId), update(), click() }.
//  (skipcontrol.create.1) The control touches no window, document or player
//  global: everything it reads and calls arrives in deps, so it runs headless.
//  (K4, R5)
function createSkipControl(deps) {}
```

- `skipcontrol.load.1` — `load(itemId)` drops the current segments and hides the button at once, then requests the segments of `itemId`; a response for an item that is no longer the loaded one is ignored. (K6)
- `skipcontrol.load.2` — A response that failed (non-200), whose body is not valid JSON, or whose body has no `segments` array leaves the control with no segments. (K6)
- `skipcontrol.update.1` — `update()` reads `currentTime()`, and shows the button labelled `skippableLabel(segment.kind)` when `findSkippable` returns a segment, or hides it when it returns null. (K4, K5, R5)
- `skipcontrol.update.2` — `update()` never seeks: entering a segment changes the button and nothing else. (R5)
- `skipcontrol.click.1` — `click()` seeks to the active segment's `endSec` through `seekTo` when a segment is active, and does nothing when none is. (R5)
- `skipcontrol.click.2` — After a click the button neither hides nor switches segment until the player's next `update()`, so the click itself issues one seek only. (R5)

The player's side:

| Element or state              | Shown when                                                                                                   |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------ |
| `#skipSegment` (index.html)   | an active segment exists at `video.currentTime`; the control toggles it through `setVisible`                  |
| `#skipSegment` label          | the active segment's kind through `skippableLabel`                                                            |
| `#skipIntro`                  | never: the button and its hardcoded 85 s nudge are replaced by `#skipSegment` (R5)                            |
| `createSkipControl` wiring     | `load(id)` on item load, `update()` on `timeupdate`, `seeked` and `loadedmetadata`, `click()` on the button's click |

Consumes: `model.SkippableKind`, `model.SkippableSegment` (phase 6); `GET /gallery/skippable/{id}` (phase 7); `seekTo` and the player's `timeupdate` / `seeked` / `loadedmetadata` events (repository `cmd/serve/frontend/index.js`).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                          | Proof                                          |
| --- | -------------------------------------------------------------------------------- | ------------------------------- | ---------------------------------------------- |
| 1   | A segment matches from `startSec` inclusive to `endSec` exclusive, and adjacent segments switch at the boundary | skippable.find.1, K4 | `node cmd/serve/frontend_test/skippable.test.js` |
| 2   | Every kind shows its own label and an unknown kind shows "Skip"                   | skippable.label.1, K5           | `node cmd/serve/frontend_test/skippable.test.js` |
| 3   | The button is visible only inside a served segment                                | skipcontrol.update.1, K4, R5    | `node cmd/serve/frontend_test/skippable.test.js` |
| 4   | Entering a segment never seeks; a click seeks to the segment's end                 | skipcontrol.update.2, skipcontrol.click.1, R5 | `node cmd/serve/frontend_test/skippable.test.js` |
| 5   | Loading an item clears segments and hides the button at once                       | skipcontrol.load.1, K6          | `node cmd/serve/frontend_test/skippable.test.js` |
| 6   | A late response for a previous item is ignored                                     | skipcontrol.load.1, K6          | `node cmd/serve/frontend_test/skippable.test.js` |
| 7   | A non-200, invalid JSON or malformed body leaves no segments                       | skipcontrol.load.2, K6          | `node cmd/serve/frontend_test/skippable.test.js` |
| 8   | The four gate node suites stay green                                              | —                               | `node cmd/serve/frontend_test/{cues,engine,splash,lab.smoke}*.js` |
| 9   | Gates are green at phase start and twice at phase end                             | —                               | `make qa`, the four node gates and `node cmd/serve/frontend_test/skippable.test.js` |

## Test cases

| Test (in `skippable.test.js`)      | Level | Proves                                | Given                                                                   | Then                                                                    | Must not                                     |
| ---------------------------------- | ----- | ------------------------------------- | ----------------------------------------------------------------------- | ----------------------------------------------------------------------- | -------------------------------------------- |
| `findSkippable boundaries`         | unit  | skippable.find.1, K4                  | segments `[12,74)` and `[74,90)`                                       | 11.9 → null, 12 → first, 73.9 → first, 74 → second, 90 → null            | match the end exclusivity wrongly            |
| `findSkippable empty`              | unit  | skippable.find.1                      | `[]`, `null` and a non-array                                             | null for every case                                                     | throw                                        |
| `labels`                           | unit  | skippable.label.1, K5                 | all six kinds, `""`, `"unknown"` and `undefined`                        | the five kind labels, then "Skip" for each of the last three             | return an empty label                        |
| `update shows and hides`           | unit  | skipcontrol.update.1, K4, R5          | a control loaded with one segment, `currentTime` walked 11 → 12 → 90    | hidden, visible with "Skip intro", hidden again                          | show the button outside the segment          |
| `update never seeks`               | unit  | skipcontrol.update.2, R5              | the same walk with a recording `seekTo`                                  | zero seeks                                                              | seek when the segment starts                 |
| `click seeks to the end`           | unit  | skipcontrol.click.1, skipcontrol.click.2, R5 | a click inside the segment                                       | exactly one `seekTo(74)` and no second seek                              | seek to the start, or seek twice             |
| `click with no segment`            | unit  | skipcontrol.click.1, R5               | a click outside every segment                                            | no `seekTo` call                                                         | seek to the last known segment               |
| `load clears and hides`            | unit  | skipcontrol.load.1, K6                | an active segment, then `load(otherId)`                                  | hidden before the request completes, segments dropped                    | keep showing the previous item's button       |
| `late response ignored`            | unit  | skipcontrol.load.1, K6                | `load(A)` then `load(B)`, then A's response arrives                      | B's segments win; A's response changes nothing                            | apply A's segments to B                      |
| `bad responses`                    | unit  | skipcontrol.load.2, K6                | non-200, invalid JSON, a body without `segments`, and an error           | no segments, the button stays hidden                                      | throw or show a segment                      |
| `wiring is one line each`          | unit  | skipcontrol.create.1, skipcontrol.load.1, skipcontrol.update.1 | the player's hooks as called from `index.js`  | `load`, `update` and `click` are the only three entry points the player calls, and no global is read | add a second seek path in `index.js` |

## Error management

| Failure                                            | Expected outcome                                                      | Test (in `skippable.test.js`) |
| -------------------------------------------------- | --------------------------------------------------------------------- | ----------------------------- |
| `GET /gallery/skippable/{id}` answers 404 or 500   | no segments, the button stays hidden                                  | `bad responses`               |
| Response body is not JSON                          | no segments, the button stays hidden                                  | `bad responses`               |
| Response body lacks a `segments` array             | no segments, the button stays hidden                                  | `bad responses`               |
| `currentTime()` returns NaN or a negative number    | no segment matches, the button stays hidden                           | `findSkippable empty`         |
| Segment whose bounds are not finite numbers        | that segment is skipped, no crash                                     | `findSkippable empty`         |

## Golden diff

None.

## Removes

None.

## Local facts

- The README gate list runs `cues.test.js`, `engine.test.js`, `splash.test.js` and `lab.smoke.js`; the headless proof of this phase is the new `cmd/serve/frontend_test/skippable.test.js`, which the phase runs at its start and end beside the gates.
- The player keeps no segment state of its own: the control owns it, so `index.js` cannot drift from `skippable.js`.

## Human required

| Artifact                                                        | Stopping point                                                                                                              | Pre-agent steps                                        | Post-agent steps                                                             |
| --------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------ | ---------------------------------------------------------------------------- |
| Playback skip control record (certifies skippable)               | After the gates are green: an annotated episode is played in a browser, which no automated check can do. | Phase 6 and 7 done, phase 8 green on `make qa` and the node suites. | Human runs the playback skip control check of the README Validation policy: the button appears only inside a segment, shows the kind label, seeks to the segment end on click and hides outside segments. |

## Implementation notes

| Run   | Commit      | Command                                                              | Result                                                                                 |
| ----- | ----------- | -------------------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| start | c55ed0e+wip | `go build -o kinoview .`                                             | exit 0                                                                                 |
| start | c55ed0e+wip | `make qa`                                                            | exit 0, 24 packages ok, 25 dupl clone groups                                            |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`                          | exit 0, all assertions passed                                                          |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`                        | exit 0, 40/40 engine tests passed                                                      |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`                        | exit 0, all assertions passed                                                          |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`                          | exit 0, lab smoke ok                                                                   |
| end   | c55ed0e+wip | `go build -o kinoview .` (pass 1)                                    | exit 0                                                                                 |
| end   | c55ed0e+wip | `make qa` (pass 1)                                                   | exit 0, 24 packages ok, 25 dupl clone groups, `internal/media` 84.2% cover             |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` (pass 1)                 | exit 0, all assertions passed                                                          |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` (pass 1)               | exit 0, 40/40 engine tests passed                                                      |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` (pass 1)               | exit 0, all assertions passed                                                          |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` (pass 1)                 | exit 0, lab smoke ok                                                                   |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` (pass 1)            | exit 0, 11/11 tests passed (fresh seed: no RNG in this suite, repeated runs identical) |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` (pass 2, first)     | exit 0, 11/11 tests passed                                                             |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2)                 | exit 0, lab smoke ok                                                                   |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` (pass 2)               | exit 0, all assertions passed                                                          |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` (pass 2)               | exit 0, 40/40 engine tests passed                                                      |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` (pass 2)                 | exit 0, all assertions passed                                                          |
| end   | c55ed0e+wip | `make qa` (pass 2)                                                   | exit 1: `internal/media/storage` `Test_startupWriteBatching/flush_on_context_cancel` `unmarshal: unexpected end of JSON input` (quality andon A05) |
| end   | c55ed0e+wip | `go build -o kinoview .` (pass 2)                                    | exit 0                                                                                 |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` (acceptance, 3 more runs) | exit 0, 11/11 tests passed each run                                              |
| end   | c55ed0e+wip | `go test ./internal/media/storage -run 'Test_startupWriteBatching' -race -count=10 -timeout=180s` | exit 0 (A05 classification: not reproducible in isolation) |
| end   | c55ed0e+wip | `go test ./internal/media/storage -run 'Test_startupWriteBatching/flush_on_context_cancel' -race -count=60 -timeout=300s` | exit 0 (A05 classification: 60/60 ok) |
| fix-start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-end | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/{cues,engine,splash}.test.js`, `lab.smoke.js`, `skippable.test.js` | exit 0 (cues ok, engine 40/40, splash ok, lab smoke ok, skippable 11/11) |
| end   | c55ed0e+wip | `go build -o kinoview .` (pass 2 after A05 fix) | exit 0 |
| end   | c55ed0e+wip | `make qa` (pass 2 after A05 fix) | exit 0, 24 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/media 84.5% cover, internal/media/storage 83.9% cover |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` (pass 2 after A05 fix) | exit 0, all assertions passed |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` (pass 2 after A05 fix) | exit 0, 40/40 engine tests passed |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` (pass 2 after A05 fix) | exit 0, all assertions passed |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` (pass 2 after A05 fix) | exit 0, lab smoke ok |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` (pass 2, 3 repeated runs) | exit 0, 11/11 tests passed each run |
| fix-start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-start | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups, internal/media 84.2% cover, internal/media/storage 84.0% cover |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 engine tests passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` | exit 0, 11/11 tests passed |
| fix-end | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-end | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/media 84.5% cover, internal/media/storage 84.2% cover |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 engine tests passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/skippable.test.js` | exit 0, 11/11 tests passed |

Andon: A05 closed (quality andon, owner fix) — `make qa` end pass 2 failed in
`internal/media/storage` `Test_startupWriteBatching/flush_on_context_cancel`
(`store_test.go:1505`, `unmarshal: unexpected end of JSON input`). The subtest
polls `os.Stat` for the persisted item file and reads it at once, while
`persistToDisk` (`internal/media/storage/store.go:442`) creates the file with
`os.O_CREATE` before truncating and encoding, so a reader that wins the race
unmarshals an empty file. The subtest and `persistToDisk` are pre-existing
(HEAD `c55ed0e`, subtest added 2026-07-22) and untouched by this worklog; it is
green in isolation (`-race -count=10` and `-race -count=60`), and end pass 1 was
green. Phase 8 is not the cause and foreign code was not edited; the line is
stopped pending A05. Phase 8 stays `In Progress` — the implementation and its
11/11 acceptance suite are on disk and green; only the second end `make qa` pass
is blocked. A05 was then closed by the fix worker (the subtest now polls with
`testboil` for a complete JSON item); on resume the end pass 2 gates were rerun
unedited and all passed, so phase 8 is Complete.

Surprises:

- The phase gates colour: `#skipSegment` reuses the existing `.skip-intro` CSS
  class (`style.css` is not assigned to this phase) and starts with
  `style="display: none"`; the control hides and shows it through `setVisible`,
  which `index.js` maps to `style.display`.
- `non-200 → done(err)` lives in the player's `fetchSkippableSegments`
  (`index.js`, `XMLHttpRequest`, one GET `/gallery/skippable/<id>`), so
  `skippable.test.js` mirrors that mapping in its fake and asserts the same
  status guard in `index.js`; the control itself only ever sees
  `done(err, json)`.
- The `Human required` row (playback skip control) stays open: its pre-agent
  steps (phases 6 and 7 done, phase 8 green on `make qa` and the node suites at
  both end passes) are met, and the browser playback is the human's check.
- `AGENTS.md` is not named by this phase, so the Package Map entry for
  `cmd/serve/frontend/` was left untouched by the phase itself (contrary to
  phases 1-5, 7 and 9, which name `AGENTS.md`); the fix worker added the skip
  control (`skippable.js`) to that line when closing R12-01.

## Review findings

### Review 12, 2026-12-27

Round 12 (the highest `R` round in the README Findings table is R11). Prior
findings on this node: A05 (quality andon, closed by fix) — verified resolved:
`internal/media/storage/store_test.go` `Test_startupWriteBatching` polls for a
complete JSON item through `testboil.CheckTrueWithinTimeout`, so the reader no
longer races `persistToDisk`; `make qa` passed twice in this session with no
`unmarshal: unexpected end of JSON input`. No prior `R` finding on node 8.

Gates run twice in one session, in different order, unedited; both passes
identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice,
24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups,
`internal/media` 84.2% cover in both, `internal/media/storage` 83.7% then
83.9%, `internal/series` 92.1%); `node cmd/serve/frontend_test/cues.test.js`
exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0;
`lab.smoke.js` exit 0; `node cmd/serve/frontend_test/skippable.test.js` exit 0,
11/11 tests passed in each of 8 repeated runs (5 in pass 1, 3 in pass 2).
Every `Test cases` row ran by its exact name. Host load 6.4-6.5 on 8 cores; no
test failed or differed.

Findings (both minor; neither reopens the phase):

- **R12-01** (minor, fix) `AGENTS.md:28`: the Package Map's
  `cmd/serve/frontend/` line still reads `//go:embed vanilla JS SPA (gallery,
  minigallery, troupe splash, events, SSE client)` and names no skip control,
  while this phase added the standalone script `cmd/serve/frontend/skippable.js`
  (embedded by `//go:embed frontend/*` at `cmd/serve/serve.go:34`, driven
  headless by `frontend_test/skippable.test.js`). The phase's Surprises records
  AGENTS.md as left untouched, but the repository convention names each new
  standalone frontend script on that line (commit 54432f9 added
  "troupe splash" when `troupe.js` landed) and every other phase of this
  worklog that added code (1-5, 7, 9) updated AGENTS.md in the same phase.
  - [x] add the skip control (`skippable.js`) to the
    `cmd/serve/frontend/` Package Map line.
- **R12-02** (minor, fix) `phase-8-frontend-skip-control.md:11`: the `Interface`
  prose says the interface is "Written to ... `cmd/serve/frontend/index.js`
  (three one-line calls)", but `index.js` holds five one-line calls to the
  control — `skipControl.load(id)` (1464), `skipControl.update()` three times
  (1596, 1618, 1620) and `skipControl.click()` (1637) — which is what the
  block's own wiring table (`load(id)` on item load, `update()` on
  `timeupdate`, `seeked` and `loadedmetadata`, `click()` on the button) and the
  `wiring is one line each` test require. The wiring itself matches the table;
  only the parenthetical disagrees with the code and with the table.
  - [x] reword the parenthetical to three entry points / five one-line calls.

Verified-good notes:

- Interface block matches `cmd/serve/frontend/skippable.js` token-for-token:
  `findSkippable(segments, time)`, `skippableLabel(kind)`,
  `createSkipControl(deps)` returning exactly `{load, update, click}`, exported
  as `module.exports` and, only when a real `window` exists, as `window.*`; no
  other public member. `index.html` carries `#skipSegment` with
  `#skipSegmentLabel`, starts `style="display: none"`, keeps the `.skip-intro`
  CSS class (`style.css:770`, no `display` rule there, so `style.display = ""`
  restores the button) and loads `skippable.js` with `defer` before `index.js`;
  `cmd/serve/serve.go:34` `//go:embed frontend/*` serves the new file at
  `/skippable.js` with no Go change.
- Clauses traced through every branch: `findSkippable` rejects a non-array
  list, a non-number, non-finite or negative time and any segment with a
  non-object body or non-finite bounds before comparing (`time >= start && time
  < end`), and returns the segment object itself or `null`
  (`skippable.find.1`, K4). `skippableLabel` uses an own-property lookup, so
  `other`, `""`, `undefined`, `null` and prototype keys all answer "Skip"
  (`skippable.label.1`, K5) and the five kinds answer their README labels.
  `createSkipControl` closes over `segments`, `active` and `loadedId` only and
  reads no global (`skipcontrol.create.1`); the `vm` context with no `window`
  or `document` drives load/update/click to `"Skip recap"` and one seek.
- `load(itemId)` sets `loadedId`, empties `segments`, clears `active` and calls
  `button.setVisible(false)` synchronously before `fetchSegments`, and the
  callback returns early when `loadedId !== itemId`, so a late response for the
  previous item cannot touch the new item's state (`skipcontrol.load.1`, K6).
  Every failure arm — `done(err)` from a non-200, from `JSON.parse` (mirrored
  in the test's `respond` exactly as `fetchSkippableSegments` in `index.js`),
  a body with no `segments` array, a non-array `segments`, a `null` body — ends
  with `segments = []` and no throw; the button was hidden at load and the next
  `update()` cannot show anything (`skipcontrol.load.2`, K6, error-management
  rows 1-3).
- `update()` reads `currentTime()` once, sets `active` to the matching segment
  or clears it, and touches only `setText(skippableLabel(segment.kind))` and
  `setVisible`; no `seekTo` call exists on that path (`skipcontrol.update.1`,
  `skipcontrol.update.2`, R5). `click()` returns early with no `active` and
  otherwise calls `seekTo(active.endSec)` once, changing neither visibility nor
  `active` (`skipcontrol.click.1`, `skipcontrol.click.2`); the player's
  `seeked` listener supplies the next `update()`. `#skipIntro` and
  `SKIP_INTRO_SEC` (the old 85 s nudge) are gone from `index.js`/`index.html`
  and the only seek the skip button can reach is `skipControl.click()`; R5's
  no-auto-skip and one-button-inside-a-segment rules hold, and no `setInterval`
  or other timer in `index.js` seeks.
- Every clause ID, acceptance row (1-9) and error-management row (1-5) is
  exercised by a live test of the same name: `findSkippable boundaries`,
  `findSkippable empty` (which also carries the `NaN`/negative `currentTime()`
  row and the non-finite-bounds row), `labels` (all six kinds, `""`,
  `"unknown"`, `undefined`, `null`), `update shows and hides`, `update never
  seeks`, `click seeks to the end`, `click with no segment`,
  `load clears and hides`, `late response ignored`, `bad responses` (7 bodies
  plus a `done(err)`) and `wiring is one line each` (entry-point set, exact
  call counts, the three video events, the absence of `skipIntro`/
  `SKIP_INTRO_SEC`, `#skipSegment`/`#skipSegmentLabel`, script order, and the
  no-global `vm` run).
- No earlier phase interface or file was weakened: `git diff` on
  `cmd/serve/frontend/index.js` is additive except the declared `#skipIntro`
  replacement (`skipIntroBtn`/`SKIP_INTRO_SEC` → `#skipSegment` +
  `skipControl`), and `index.html` differs only by the new `<script>` and the
  renamed button. `internal/series/`, `internal/model/`, `internal/media/`
  (phase 7 route) and `internal/agents/` are untouched since their phases, and
  the four pre-existing node gates stay green in both passes.

The `Human required` row (playback skip control record, certifies skippable)
stays open as recorded; its pre-agent steps (phases 6 and 7 done, phase 8 green
on `make qa` and the node suites at both end passes) are now met, and the
browser playback is the human's check.