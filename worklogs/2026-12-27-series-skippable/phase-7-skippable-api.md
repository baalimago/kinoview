# Phase 7 — Skippable API

**Parent:** skippable · **Class:** contract · [README](README.md)

## Goal

Serve the stored skippable segments of one item as JSON on a read route that is always mounted, whether or not a skipper is configured.

## Interface

Written to `internal/media/index_handlers_skippable.go`, registered on the indexer mux in `internal/media/index.go`. The mux is mounted under `/gallery/` (`http.StripPrefix("/gallery", …)` in `cmd/serve/serve_setup.go`), so the public route is `GET /gallery/skippable/{id}`.

| Method | Path                      | Request | Responses                                                                                       |
| ------ | ------------------------- | ------- | ----------------------------------------------------------------------------------------------- |
| `GET`  | `/gallery/skippable/{id}` | none    | `200` `{"segments":[{"startSec":12,"endSec":74,"kind":"intro"}]}`; `404` unknown item; `405` any other method |

- `route.getskippable.1` — A 200 body is `{"segments":[…]}` where `segments` is always a JSON array (`[]` when the item carries none) of the item's stored segments sorted by `startSec` ascending, each with `startSec`, `endSec` and the kind it was stored with. (K2)
- `route.getskippable.2` — An id that is not in the store answers 404 with no body. (K2)
- `route.getskippable.3` — Any method other than `GET` answers 405. (K2)
- `route.getskippable.4` — The body is the item's stored segments read from the store snapshot: no scan, no fingerprint, no frame and no model runs on this path, and nothing is derived at read time. (R4, R2)
- `route.getskippable.5` — The route is registered on the indexer mux unconditionally, so it answers whether or not a skipper is configured. (K2)

Handler: `func (i *Indexer) skippableHandler() http.HandlerFunc`, mounted as `mux.HandleFunc("GET /skippable/{id}", i.skippableHandler())` in `Indexer.Handler()`.

Consumes: `model.Item.Skippable`, `model.SkippableSegment`, `model.SkippableKind` (phase 6); `media.Storage.Snapshot` (repository).

## Acceptance criteria

| #   | Criterion                                                                        | Proves                        | Proof                                      |
| --- | -------------------------------------------------------------------------------- | ----------------------------- | ------------------------------------------ |
| 1   | An annotated item answers 200 with its segments sorted by start                   | route.getskippable.1, K2      | `TestSkippableHandler_Sorted`               |
| 2   | An item with no segments answers `{"segments":[]}`, never `null`                  | route.getskippable.1, K2      | `TestSkippableHandler_Empty`                |
| 3   | An unknown id answers 404                                                          | route.getskippable.2, K2      | `TestSkippableHandler_NotFound`             |
| 4   | A non-GET method answers 405                                                       | route.getskippable.3, K2      | `TestSkippableHandler_MethodNotAllowed`     |
| 5   | The body is read from the store and nothing is computed at read time              | route.getskippable.4, R4, R2  | `TestSkippableHandler_StoredOnly`           |
| 6   | The route answers on an indexer built with no skipper                              | route.getskippable.5          | `TestSkippableHandler_MountedWithoutSkipper` |
| 7   | The public path `/gallery/skippable/{id}` reaches the handler                      | route.getskippable.5, K2      | `TestSkippableHandler_PublicPath`           |
| 8   | Gates are green at phase start and twice at phase end                             | —                             | `make qa` and the five gate commands        |

## Test cases

| Test                                      | Level | Proves                  | Given                                                        | Then                                                        | Must not                                     |
| ----------------------------------------- | ----- | ----------------------- | ------------------------------------------------------------ | ----------------------------------------------------------- | -------------------------------------------- |
| `TestSkippableHandler_Sorted`              | unit  | route.getskippable.1, K2 | a store item carrying `[20,30)` and `[10,20)` segments       | 200, the 10 s segment first, both with their stored kinds    | return the stored order unsorted             |
| `TestSkippableHandler_Empty`               | unit  | route.getskippable.1, K2 | an item with no segments                                     | 200, body `{"segments":[]}` byte for byte                    | emit `null` or omit the key                  |
| `TestSkippableHandler_NotFound`            | unit  | route.getskippable.2, K2 | an unknown id                                                | 404, empty body                                              | answer 200 with an empty list                |
| `TestSkippableHandler_MethodNotAllowed`    | unit  | route.getskippable.3, K2 | POST, PUT, DELETE and PATCH on the route                     | 405 for each                                                 | serve the body for a POST                    |
| `TestSkippableHandler_StoredOnly`          | unit  | route.getskippable.4, R4, R2 | a fake fingerprinter, scanner and renderer wired to the indexer | none of them is called during the request                    | decode audio or render frames on a read      |
| `TestSkippableHandler_MountedWithoutSkipper` | unit | route.getskippable.5     | an indexer with no skipper configured                         | the route answers 200                                        | gate the route on the skipper flag            |
| `TestSkippableHandler_PublicPath`          | unit  | route.getskippable.5, K2 | the serve mux with `/gallery/` stripped                       | `GET /gallery/skippable/<id>` returns the same body          | register the route outside the gallery mux   |

## Error management

| Failure                       | Expected outcome                     | Test                                    |
| ----------------------------- | ------------------------------------- | --------------------------------------- |
| Unknown item id               | 404, empty body                      | `TestSkippableHandler_NotFound`         |
| Method other than GET         | 405                                  | `TestSkippableHandler_MethodNotAllowed` |
| Item exists with no segments  | 200 with `{"segments":[]}`, never a 404 | `TestSkippableHandler_Empty`            |

## Golden diff

None.

## Removes

None.

## Local facts

None.

## Human required

None.

## Implementation notes

| Run   | Commit      | Command                                        | Result                                                          |
| ----- | ----------- | ---------------------------------------------- | --------------------------------------------------------------- |
| start | c55ed0e+wip | `go build -o kinoview .`                        | exit 0                                                          |
| start | c55ed0e+wip | `make qa`                                       | exit 0, 24 packages ok, 25 dupl clone groups                    |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`     | exit 0, all assertions passed                                   |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`   | exit 0, 40/40                                                   |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`   | exit 0, all assertions passed                                   |
| start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`     | exit 0, lab smoke ok                                            |
| end   | c55ed0e+wip | `go build -o kinoview .`                        | exit 0 (pass 1, pass 2)                                         |
| end   | c55ed0e+wip | `make qa`                                       | exit 0 twice, 24 packages ok, 25 dupl clone groups              |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js`     | exit 0, all assertions passed (passes 1 and 2)                  |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js`   | exit 0, 40/40 (passes 1 and 2)                                  |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js`   | exit 0, all assertions passed (passes 1 and 2)                  |
| end   | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js`     | exit 0, lab smoke ok (passes 1 and 2)                           |
| end   | c55ed0e+wip | `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1` | 7/7 acceptance tests ok |
| end   | c55ed0e+wip | `go test ./internal/media -run 'TestSkippableHandler_' -race -count=3 -shuffle=on` | ok (twice)    |
| fix-start | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-start | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-start | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-end | c55ed0e+wip | `go build -o kinoview .` | exit 0 |
| fix-end | c55ed0e+wip | `make qa` | exit 0, 24 packages ok, 25 dupl clone groups, internal/media 84.5% |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/cues.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/engine.test.js` | exit 0, 40/40 |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/splash.test.js` | exit 0, all assertions passed |
| fix-end | c55ed0e+wip | `node cmd/serve/frontend_test/lab.smoke.js` | exit 0, lab smoke ok |
| fix-end | c55ed0e+wip | `go test ./internal/media -run 'TestSkippableHandler_' -race -count=3 -shuffle=on` | ok (twice), all 7 acceptance tests, mounted-mux and public-path POST/PUT/DELETE/PATCH answer 405 |

Andon: none.
Surprises:

- The signed mount `GET /skippable/{id}` is method-prefixed, so without a second registration a non-GET request on the indexer mux fell through to the pre-existing `/` catch-all (`Storage.ListHandlerFunc`) instead of a 405 (R10-01); the method-less `/skippable/{id}` pattern now sits beside the signed GET mount and routes every non-GET method to the same handler, which answers 405.
- `Indexer` carries the series scan seams (`seriesFingerprinter`, `seriesScanner`, `seriesRenderer`) so `TestSkippableHandler_StoredOnly` can wire counting fakes; the skippable read path never reads them.
- `cmd/serve/serve_setup.go` already mounts `indexer.Handler()` under `/gallery/` with `http.StripPrefix("/gallery", …)`, so the public path needed no serve edit.

## Review findings

### Review 10, 2026-12-27

Findings:

- **R10-01** `major` · check 2 · `internal/media/index.go:791`: the route is
  mounted as `mux.HandleFunc("GET /skippable/{id}", i.skippableHandler())`, so a
  non-GET request on the mounted indexer mux — and therefore on the public
  `GET /gallery/skippable/{id}` path — never reaches the handler. Go's
  `ServeMux` has no method mismatch to report because the pre-existing `/`
  catch-all (`Storage.ListHandlerFunc`) matches the path, so POST, PUT, DELETE
  and PATCH are served `200` with the paginated store listing instead of the
  `405` clause `route.getskippable.3` / K2 requires. `TestSkippableHandler_MethodNotAllowed`
  drives the bare handler (`getSkippable(indexer.skippableHandler(), …)`), so
  acceptance row 4 and the test case row "POST, PUT, DELETE and PATCH on the
  route" never observe the served route.
  - Failure scenario: with the store holding one item, `POST /gallery/skippable/ep-7`
    (or PUT/DELETE/PATCH) answers `200` with `model.PaginatedResponse[model.Item]`
    from `storage.ListHandlerFunc`; reproduced against the same pattern pair
    (`"/"` plus `"GET /skippable/{id}"`) with the toolchain's `net/http.ServeMux`.
  - Checklist: [ ] make the mounted route answer 405 for non-GET methods — e.g.
    keep the signed `GET /skippable/{id}` registration and also register the
    method-less `/skippable/{id}` pattern, which the handler already answers 405
    — and add a subtest proving POST/PUT/DELETE/PATCH through `Indexer.Handler()`
    (and through the `/gallery/` strip mount in `TestSkippableHandler_PublicPath`).

Verified-good notes:

- Interface block matches `internal/media/index_handlers_skippable.go`
  token-for-token after gofmt: `skippableHandler` has the declared signature,
  the mux registration is present verbatim in `Indexer.Handler()`, and the new
  unexported members (`skippableResponse`, `itemByID`, `sortedSkippable`) expose
  no public surface beyond it.
- Clauses `.1`, `.2`, `.4` and `.5` traced end to end: the handler reads
  `i.store.Snapshot()` once, resolves the item by `r.PathValue("id")`, copies
  the stored slice before `sort.SliceStable` by `StartSec` (so the snapshot is
  never reordered in place and the order is deterministic for equal starts),
  marshals `skippableResponse` with a non-nil slice so an empty set is
  `{"segments":[]}` with no trailing newline, writes `404` with no body for an
  unknown id, and never touches `seriesFingerprinter`, `seriesScanner`,
  `seriesRenderer` or any agent (`TestSkippableHandler_StoredOnly` counts one
  `Snapshot`, zero other store calls and zero seam calls). `GET /skippable/{id}`
  is registered unconditionally in `Indexer.Handler()`, independent of every
  skipper/agent field (`TestSkippableHandler_MountedWithoutSkipper`).
- Clause `.3` holds at the handler: `Allow: GET` is set and every non-GET method
  answers 405 with no body. Only the mounted route escapes it (R10-01).
- Every clause ID is named by a live subtest and all seven test cases run:
  `route.getskippable.1` (`_Sorted` ×2, `_Empty`), `.2` (`_NotFound`), `.3`
  (`_MethodNotAllowed`, 4 methods), `.4` (`_StoredOnly`), `.5`
  (`_MountedWithoutSkipper`, `_PublicPath` ×2). Acceptance by name
  `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1`: 7/7 ok,
  and `-race -count=3 -shuffle=on` ok twice.
- Coverage: `index_handlers_skippable.go` `itemByID` and `sortedSkippable` 100%,
  `skippableHandler` 76.5% (the uncovered arms are the unreachable
  `json.Marshal` error — the stored floats are finite by K1 validation — and the
  `ResponseWriter` write error); `internal/media` 84.2% in both `make qa` passes.
- No earlier phase interface or file was weakened: the phase touched only
  `internal/media/index_handlers_skippable.go`, its test, `internal/media/index.go`
  (the three unexported series seam fields plus the one route registration; the
  `Close`/`cascadeWG` hunk is phase 6's R6-01/A04 fix) and the `AGENTS.md`
  Package Map entry. `internal/series/`, `internal/model/`, `storage/` and
  `internal/agents/` are untouched since phases 5, 6 and 9.
- Gates twice in one session in two orders, unedited and identical:
  `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages
  ok, gofumpt/staticcheck/vet/fix clean, 25 dupl clone groups);
  `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0
  (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0.

### Review 11, 2026-12-27

Findings: none. R10-01 verified resolved.

Verified-good notes:

- **R10-01 resolved.** `internal/media/index.go:789-795` registers the signed
  `GET /skippable/{id}` pattern and, beside it, the method-less
  `/skippable/{id}` pattern, both pointing at `i.skippableHandler()`; the
  handler's doc comment records why (a non-GET request must reach the handler's
  405 instead of the `/` catch-all store listing). The signed pattern is
  strictly more specific, so `GET` still reaches the same handler through the
  unchanged `mux.Handle("/", i.store.ListHandlerFunc())` catch-all, and `HEAD`
  (which a `GET` pattern matches) answers 405 per clause `route.getskippable.3`.
- The fix is proved through the served route, not just the bare handler:
  `TestSkippableHandler_MethodNotAllowed` adds four
  `route.getskippable.3 {POST,PUT,DELETE,PATCH} on the mounted mux answers 405`
  subtests (asserting status 405, `Allow: GET` and an empty body) and
  `TestSkippableHandler_PublicPath` adds four
  `route.getskippable.3 {…} on the public path answers 405` subtests through
  `mux.Handle("/gallery/", http.StripPrefix("/gallery", indexer.Handler()))` —
  the same mount the serve wiring uses at `cmd/serve/serve_setup.go:554`.
  `go test ./internal/media -run 'TestSkippableHandler_MethodNotAllowed|TestSkippableHandler_PublicPath' -v -count=1`: 14/14 subtests pass.
- No regression in the paths changed since round 10: the handler body is
  unchanged (only its doc comment gained the mounting note), the two new
  registrations are additive and leave the `/`, `/video/`, `/streams/`,
  `/image/`, `/recommend`, `/suggestions`, `/shows`, `/log` and `/ws` patterns
  untouched, and `TestSkippableHandler_PublicPath`'s
  "registered inside the gallery mux only" subtest still answers 404 for
  `/skippable/{id}` on the outer mux.
- Clauses `.1`–`.5` still hold unchanged: the handler reads one `Snapshot`,
  copies before `sort.SliceStable`, answers 404 with no body for an unknown id,
  `{"segments":[]}` for an empty set, and touches no scan seam or agent
  (`TestSkippableHandler_StoredOnly`, `_MountedWithoutSkipper`). All seven test
  cases run by name: `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1`
  7/7 ok, and `-race -count=3 -shuffle=on` ok twice in one session.
- Gates twice in one session in two orders, unedited and identical:
  `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages
  ok, gofumpt/staticcheck/vet/fix clean, 25 dupl clone groups, `internal/media`
  84.2% and 84.5% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0;
  `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js`
  exit 0.