# Series skippable segments

## Goal

Kinoview detects repeated content across the episodes of one series and exposes each episode's skippable intervals to the player as a skip button. A local audio fingerprint and offset scan nominate candidate repeats. An opt-in vision-capable skipper agent inspects the candidates, renders frames at the run boundaries, and writes validated skippable segments to the item store. The player shows one button inside an active segment and seeks only on click. All read paths stay local and deterministic; the only model or network call happens inside a skipper run.

## Glossary

| Term              | Meaning                                                                                          |
| ----------------- | ------------------------------------------------------------------------------------------------ |
| Episode           | A video item that `series.Group` places in a series.                                             |
| Fingerprint frame | One 0.5 s audio window, sampled every 0.25 s, reduced to a unit 16-band vector and an RMS value. |
| Offset            | Time difference between the same repeated content in two episodes.                               |
| Anchor key        | A 16-bit sign pattern of one fingerprint frame, used to nominate offsets by voting.              |
| Candidate         | A repeated interval that the scanner finds in two or more episodes.                              |
| Scan unit         | One season of a series: normalized show key plus season number, with that season's episodes. Skipper and scanner operate on scan units. |
| Segment           | A half-open `[startSec, endSec)` interval with a skippable kind.                                 |
| Skipper            | The opt-in agent that verifies candidates with frames and writes annotations for one scan unit.  |
| Series digest     | Canonical hash of the scan-unit key, sorted episode id/size/mtime, fingerprint/scanner versions and parameters, scan mode, and SkipperVersion. |

## Algorithm

### 1. Fingerprint one episode

```text
audio (ffmpeg, 8 kHz mono, nice -n 19, head/tail window or full scan)
   │ 0.5 s window, 0.25 s hop
   ▼
[f0][f1][f2][f3] ...        one frame every 0.25 s
   │ FFT → 16 log bands → mean-centre → unit vector v
   ▼
timeline: (t, v, rms), (t, v, rms), ...
```

```text
for t = 0, 0.25, 0.50, ... where t + 0.5 <= duration:
    w = pcm[t : t + 0.5]
    rms = sqrt(mean(w²))
    if rms < 0.002:
        emit {t, silent: true, rms}
        continue
    b[k] = log energy of fft(hann(w)) in band k, k = 0..15
    v = unit(b - mean(b))
    emit {t, v, rms}
```

### 2. Nominate offsets for one episode pair (A, B)

```text
B index:  key → [j, j, ...]

A[i] key ──lookup──► B[j] ──► vote offset = j − i
A[i+1]   ──lookup──► B[j+1] ──► vote offset = j − i
                               
offset histogram:  ▁▁▁▂▁█▁▁▁▂▁▁▁
                         ▲ peaks = candidate offsets
```

```text
bIndex = {}
for j, f in B:
    if f.silent: continue
    key = signBits(f.v)                 // 16-bit pattern
    bIndex[key].append(j)

votes = {}
for i, f in A:
    if f.silent: continue
    for key in probeKeys(f):            // exact key + one-bit flips
        if len(bIndex[key]) > 16: continue
        for j in bIndex[key]:
            votes[j - i] += 1

candidates = localPeaks(votes)          // several peaks, not only the top
```

Peaks are local maxima at least 8 frames apart with at least 3 votes; take at most 8 peaks per pair.

### 3. Verify one candidate offset

```text
A:     ▁▁▁██████████▁▁▁
B:     ▁▁▁██████████▁▁▁     shifted by offset d
cos:    0.1  0.95 0.97 0.2
             └─ run ≥ 3 s ─┘
```

```text
for i in aligned frames at offset d:
    m[i] = max(cos(A[i], B[i + d + s]) for s in {-1, 0, +1})
    ok[i] = m[i] >= 0.90 and both frames are not silent

for run in contiguous(ok, maxGap = 1):
    if run.length * 0.25 >= 3.0:
        emit match(A[run], B[run + d], score = mean(m[run]))
```

A gap frame is allowed inside a run but does not extend the boundaries and does not count toward duration or score.

### 4. Group matches across episodes

```text
ep1 [12, 74] ─────┐
                  ├──► one candidate, support 3
ep2 [14, 76] ─────┤
                  │
ep3 [11, 73] ─────┘
```

```text
matches = all pair matches over all episode pairs
union linked intervals (union-find); also link same-episode intervals when
overlap >= half of the shorter interval
for cluster in clusters:
    perEpisode = merge overlapping intervals in each episode
    if distinct episodes >= 2:
        emit candidate {support, score, segments: perEpisode}
sort by support desc, score desc; cap 20
```

### 5. Skipper and skip UI

The skipper receives candidates with item id, start, end and score. It renders 480 px frames at the boundaries, writes validated kinds, or clears the series set. `GET /gallery/skippable/{id}` returns the segments; the player shows one button while `start ≤ t < end` and seeks to `end` on click.

## Flows

Skipper tick:

```text
tick (skipperInterval)
  │
  ▼
Snapshot() ──► Group(items) ──► scan units (>=2 episodes, digest changed)
  │                                     │
  │◄────────────────────────────────────┘
  ▼
Fingerprinter.Ensure(each episode) ──► Fingerprint
  │ fewer than 2 fingerprints → log and skip
  ▼
Skipper.AnalyzeSeries(scan unit)
  ├── series_find_repeats ──► Fingerprinter.Ensure + Scanner.Scan
  ├── series_render_frames ──► FrameRenderer ──► 480 px JPEG
  └── series_write_skippable ──► SkippableWriter.SetSkippable
                                        │
  ◄─────────────────────────────────────┘
  ▼
persist scan-unit digest and cursor to StatePath
```

Player playback:

```text
player opens item id
  │ GET /gallery/skippable/{id}
  ▼
SkippableHandlerFunc ──► {"segments":[...]}
  │
  ▼
player state.segments
  │ timeupdate / seeked / loadedmetadata
  ▼
findSkippable(segments, currentTime) ──► segment or none
  │
  ▼
#skipSegment shown with label ── click ──► seekTo(segment.endSec)
```

## Status board

**Line:** running

| #   | Node | Parent | Class | Interface | Status |
| --- | ---- | ------ | ----- | --------- | ------ |
| 1 | Series identity | series | contract | `series.Group`, `series.ScanUnit` | Complete |
| 2 | Audio extraction | series | contract | `series.Extractor` | Complete |
| 3 | Audio fingerprint | series | contract | `series.Fingerprinter` | Complete |
| 4 | Repeat scanner | series | contract | `series.Scanner` | Complete |
| 5 | Frame renderer | series | contract | `series.FrameRenderer` | Complete |
| 6 | Skippable writer | skippable | contract | `agents.SkippableWriter` | Complete |
| 7 | Skippable API | skippable | contract | `GET /gallery/skippable/{id}` | Complete |
| 8 | Frontend skip control | skippable | contract | `skippable.js` and DOM/state | Complete |
| 9 | Find repeats tool | skipper | contract | `series_find_repeats` schema | Complete |
| 10 | Render frames tool | skipper | contract | `series_render_frames` schema | Complete |
| 11 | Write skippable tool | skipper | contract | `series_write_skippable` schema | Complete |
| 12 | Skipper agent | skipper | contract | `agents.Skipper` | Complete |
| 13 | Skipper runtime and wiring | skipper | composition | `skipper.Runtime` | Complete |

## Scope

Not built: auto-skip or an auto-skip setting; manual annotation UI; in-episode repetition detection; subtitle or transcript analysis; OCR; SSE push for annotations; video fingerprinting (the skipper's rendered frames are the only visual evidence); changes to slivingdoc, butler, concierge or troupe.

The skipper requires a vision-capable model. Without a configured model, analysis is off and the skip API still mounts.

Default scans fingerprint only the first 8 minutes and last 4 minutes of each episode; mid-episode bumpers require full-scan mode. Known-repeat template matching after the first discovery is deferred to a later optimization.

## Root facts

- **R1** `series.Group` is the only series definition; the shows browser and the skipper consume it. Binds: series, skipper.
- **R2** Fingerprint, scan, frame render and API paths are local and deterministic. Only a skipper run makes model or network calls. Binds: series, skippable, skipper.
- **R3** An annotation set comes from the skipper's write tool only. Every write is validated first and replaces the whole scan-unit set; an invalid request changes nothing. Binds: skippable, skipper.
- **R6** The scanner proves signal repetition, not skippability. The skipper assigns a kind or clears the segment. Binds: series, skipper.
- **R7** The first cut is audio-only. Video evidence comes only from rendered frames of nominated candidates. Binds: series, skipper.
- **R8** A browser series remains one `model.ShowSeries`; a scan unit is one season of it. Scanner, skipper, digest and writes operate on scan units. Binds: series, skipper.
- **S1** Series grouping preserves the pre-existing library browser grouping, ordering and filtering. Binds: series, skipper.
- **S2** Fingerprints are cached per item and reused when fingerprint version, item id, file size and mtime match; writes are atomic; extraction failures leave the previous cache intact. Binds: series, skipper.
- **S3** The scanner is pure, deterministic and independent of input order. Binds: series, skipper.
- **S4** The scan nominates offsets by anchor votes, then verifies runs with cosine at those offsets only. Binds: series, skipper.
- **S5** The frame renderer returns 480 px JPEG frames in request order, with no files written and no partial results. Binds: series, skipper.
- **S7** A scan-unit digest includes every version, parameter and scan mode that can change annotations. Binds: series, skipper.
- **K1** A segment has a finite start and end, `0 <= start < end`, one of six kinds, sorted and non-overlapping; adjacent segments are allowed. Validation runs before any write. Binds: skippable, skipper.
- **E2** An analysis succeeds only after `series_write_skippable` accepts one complete annotation set. A valid write replaces the scan-unit-wide set: listed episodes are set, unlisted episodes are cleared. Binds: skipper, skippable.

## series (sub-package)

Facts:

- **S6** The extractor decodes with `nice -n 19 ffmpeg` to 8 kHz mono PCM over a pipe, drains stderr, cancels on context, deduplicates head/tail overlap, and returns absolute media timestamps. Binds: series.
- **S8** `model.Item.Size` and `model.Item.ModTime` come from repository ingest: recursive watcher `checkFile` fills both from its `os.Stat` result on every emitted item; store `loadPersistedItems` fills both by statting the underlying path; and a bare `Store` re-store with an empty incoming ID keeps the stored item ID and metadata while taking the incoming size and mtime. Binds: series.

Parameters:

| Parameter                       | Default                                            | Decided by |
| ------------------------------- | -------------------------------------------------- | ---------- |
| FingerprintVersion              | 1                                                  | plan       |
| Audio window / hop              | 0.5 s / 0.25 s (4 Hz)                              | plan       |
| Audio bands                     | 16 log-spaced, 40–4000 Hz                          | plan       |
| Min audio RMS                   | 0.002                                              | plan       |
| Audio sample rate / nice level  | 8000 Hz / 19                                       | plan       |
| Head / tail window              | 8 min / 4 min (0 = full scan)                      | plan       |
| Anchor key                      | 16-bit sign pattern, probe one-bit flips near zero | plan       |
| Probe margin                    | 0.08                                               | plan       |
| Max key occurrences per episode | 16                                                 | plan       |
| Min votes / max peaks per pair  | 3 / 8                                              | plan       |
| Peak suppression radius         | 8 frames                                           | plan       |
| AudioMinCosine                  | 0.90                                               | plan       |
| Alignment tolerance             | ±1 frame                                           | plan       |
| Max gap in a run                | 1 frame                                            | plan       |
| Same-episode link overlap       | ≥ 50% of shorter interval                          | plan       |
| MinDurationSec                  | 3.0                                                | plan       |
| MinSupport                      | 2 episodes                                         | plan       |
| MaxCandidates                   | 20                                                 | plan       |
| FrameWidth / MaxFramesPerRender | 480 px / 6                                         | plan       |
| Fingerprint cache path          | `<cacheDir>/series/fingerprints/<itemId>.json`     | plan       |

## skippable (sub-package)

Facts:

- **K2** `GET /gallery/skippable/{id}` returns sorted `{"segments":[...]}` with `[]` when empty, 404 for an unknown item, and refuses non-GET methods. Binds: skippable.
- **K3** Re-scan preserves the stored `Skippable` list whether or not the incoming item already has an ID; only a skippable write changes it. A scan-unit-wide write validates every episode before any change and leaves cache and disk unchanged on failure. Binds: skippable.
- **K4** The visibility rule is half-open: `startSec <= t < endSec`; the player shows the label for the active segment and hides the button otherwise. Binds: skippable.
- **K5** Labels: recap → "Skip recap", intro → "Skip intro", credits → "Skip credits", preview → "Skip preview", bumper → "Skip bumper", other or unknown → "Skip". Binds: skippable.
- **K6** On item load the player clears segments and hides the button at once; a late response for a previous item is ignored; non-200 or invalid JSON means no segments. Binds: skippable.
- **R4** Annotations live on items, survive restarts and re-scans, and are never derived at read time. Binds: skippable.
- **R5** The player never auto-skips. The button is visible only inside a served segment, and seeking happens only on click. Binds: skippable.

Parameters:

| Parameter       | Default                                       | Decided by |
| --------------- | --------------------------------------------- | ---------- |
| Skippable kinds | recap, intro, credits, preview, bumper, other | plan       |
| Route           | `GET /gallery/skippable/{id}`                 | plan       |
| Visibility      | `[startSec, endSec)`                          | plan       |
| Auto-skip       | off                                           | plan       |

## skipper (sub-package)

Facts:

- **E1** All tools are bound to one scan unit. Item ids outside the bound scan unit are rejected. Binds: skipper.
- **E3** Each tick examines at most one eligible scan unit after a persisted ascending cursor, wrapping at the end; unchanged digest causes zero skipper calls; failed units stay eligible without starving later units. Binds: skipper.
- **E4** A failure before an accepted write leaves digest and annotations unchanged. If digest persistence fails after an accepted write, annotations stay in place and digest stays unchanged so the next tick retries idempotently. Binds: skipper.
- **E5** With no skipper model flag, no skipper, goroutine or model call exists; the skip read route still mounts. Binds: skipper.
- **E6** Runtime does not scan; `series_find_repeats` owns scanning. Runtime ensures fingerprints first and skips the skipper if fewer than two episodes succeed. Binds: skipper.

Parameters:

| Parameter         | Default                                                                 | Decided by |
| ----------------- | ----------------------------------------------------------------------- | ---------- |
| `-skipper`    | `""` (off)                                                              | plan       |
| `-skipperInterval` | 1h                                                                      | plan       |
| `-skipperTimeout`  | 10m                                                                     | plan       |
| Startup delay     | 1m                                                                      | plan       |
| SkipperVersion     | 1                                                                       | plan       |
| State path        | `<configDir>/skipper/state.json`                                         | plan       |
| Min episodes      | 2                                                                       | plan       |
| Tools             | `series_find_repeats`, `series_render_frames`, `series_write_skippable` | plan       |

## Validation policy

### Gates

```sh
go build -o kinoview .
make qa
node cmd/serve/frontend_test/cues.test.js
node cmd/serve/frontend_test/engine.test.js
node cmd/serve/frontend_test/splash.test.js
node cmd/serve/frontend_test/lab.smoke.js
```

### Human checks

- **Live skipper run** (certifies skipper and root): run `kinoview serve -skipper <vision-capable model> -skipperInterval 10s -skipperTimeout 10m <dir>` on a season with two or more episodes; inspect logs, `curl /gallery/skippable/<id>`, verify the state file, wait for two ticks, and confirm the second tick makes no model call.
- **Playback skip control** (certifies skippable): play an annotated episode; the button appears only inside a segment, uses the kind label, seeks to the segment end on click, and hides outside segments.
- **Scan calibration** (certifies series): run on one real season, compare nominated candidates against known intro, recap and credits boundaries, and record misses or false positives as findings; any parameter change needs a README amendment and sign-off.

Every gate runs once at phase start and twice at phase end, unedited.

## Findings

| ID  | Severity | Node | Owner | Status | Summary |
| --- | -------- | ---- | ----- | ------ | ------- |
| V1-01 | major | root | fix | Closed | check 5 · Root facts, `## series (sub-package)`, `## skippable (sub-package)`, `## skipper (sub-package)`: S1, S2, S3, S4, S5 and S7 bind series and skipper members but are defined in the series section; K1 binds skippable and skipper members but is defined in the skippable section; E2 binds skipper and skippable members but is defined in the skipper section; R4 and R5 bind only skippable members but are defined in Root facts · move S1–S5, S7, K1 and E2 to Root facts and R4, R5 to the skippable sub-package facts |
| V1-02 | major | root | fix | Closed | check 4 · facts K3 and K5 (`Binds: skippable`) and E5 (`Binds: skipper`) are cited by clauses on members of the other node: phase 11 `writeskippable.call.1`, `writeskippable.call.2`, `writeskippable.call.4` and `writeskippable.specification.1` cite K3 and K5; phase 7 `route.getskippable.5` cites E5 · add the cited node to each Binds line (which places K3, K5 and E5 in Root facts per check 5) or drop the citation from the phase clause |
| V1-03 | major | 2 | fix | Closed | check 3 · phase 2 `Consumes: series.Params, series.Window, series.AudioSpan (phase 1)`: `series.AudioSpan` is declared by phase 2 itself and phase 1 declares no AudioSpan, so the entry names no lower-numbered provider · drop `series.AudioSpan` from the Consumes line, or move its declaration into phase 1 |
| V1-04 | major | 3 | fix | Closed | check 3 · phase 3 `Consumes`: `series.Fingerprint` is attributed to phase 1 but is declared by phase 3 itself, and `series.Window` is attributed to phase 2 but is declared by phase 1 · drop `series.Fingerprint` from the Consumes line and attribute `series.Window` to phase 1 |
| A01 | design andon | 1 | maintainer | Closed +wip | phase 1 `series.ScanUnit.Episodes[].Size` and `.ModTime` (clause `group.scanunits.2`, acceptance row 4, `TestGroupContract_EpisodeIdentity`): `model.Item` carries no file size or mtime and the test case forbids stat'ing the file, so `Group.ScanUnits` has no input to fill the two fields · name the source of size and mtime (a `model.Item` field the watcher and store populate, or a stat inside `ScanUnits` with the test case amended) |
| A02 | quality andon | 1 | maintainer | Closed +wip | host CPU saturation (loadavg ~18-19 on 8 cores) exposes pre-existing timing-sensitive tests: end pass 1 ok, end pass 2 failed storage `Test_AddToClassificationQueue_dedup_concurrent` (0 admitted in 50ms); earlier classify `TestCommand_Run_no_items_found` (100ms deadline) and storage 30s package timeout · `make qa` · `internal/media/storage Test_AddToClassificationQueue_dedup_concurrent` · c55ed0e+wip |
| R1-01 | minor | 1 | fix | Closed +wip | check 5 · `internal/model/item.go:45`: the phase deleted the pre-existing doc comment on `SubtitlePaths` (the 2026-07-23 subtitle-association field contract); behaviour unchanged and phase `Removes: None`, so the deletion is an unintended documentation loss · restore the comment (the `Item` field tokens stay identical to the Interface block) |
| R1-02 | minor | 1 | fix | Closed +wip | check 2/3 · `internal/media/index_handlers_shows.go:22-131`: the show-name/season/episode parser (`showREs`, `extractShowNameFromPath`, `parseSeasonEpisodeFromPath`, `extractShowMetadata`) is a verbatim second copy of `internal/series/group.go:20-27,184-281`, kept alive only by `internal/media/suggestion_view.go:23-24`; the grouping path is single (R1 holds for the shows page) but the parser halves can drift with no agreement test · route `internal/media` positions through `series.Group` (or a shared parser) or pin both parsers with one test |
| R1-03 | minor | 1 | fix | Closed +wip | check 3 · clauses `item.size.1` and `item.modtime.1` are asserted by `TestRecursiveWatcher_CheckFileIdentity`, `TestStore_LoadPersistedItemsFileIdentity` and `TestStore_BareRestoreIdentity` but no test names those IDs (the subtest names carry only `watcher.checkfile.1`, `store.loadpersisteditems.1`, `store.store.1`) · add a subtest naming each field clause |
| R1-04 | minor | 1 | fix | Closed +wip | check 5 · `AGENTS.md` Package Map (`internal/` tree) lists every other package but not the new `internal/series` this phase created · add it beside `internal/media` |
| R2-01 | minor | 2 | fix | Closed +wip | check 2 · `internal/series/extract.go:219` and `internal/series/identity.go:128-133`: `spanPlans` treats a negative `HeadSec`/`TailSec` as zero (`<= 0`, so `Window{HeadSec: -5}` decodes the whole file as one span) while `Params.ScanMode` compares `== 0` and reports `headtail`, so a `Params` with a negative window is digested as headtail (S7) but extracted as a full scan, against clause `extractor.extract.2`; the phase Surprises note claims the two rules match, which they do not · clamp negative window sides consistently in both members (or reject a negative window at the seam) and add a contract subtest naming `extractor.extract.2` |
| R2-02 | minor | 2 | fix | Closed +wip | check 2 · `AGENTS.md:86-89` Package Map: the `internal/series` block lists only `group.go`, `identity.go`, `digest.go` and calls the package "Series identity"; the `extract.go` audio seam (`AudioSpan`, `CommandRunner`, `Extractor`, `NewExtractor`) this phase added is missing · add `extract.go` to the map and widen the package comment |
| R3-01 | minor | 3 | fix | Closed +wip | check 5 · `AGENTS.md:86-91`: the Package Map block for `internal/series` lists `group.go`, `identity.go`, `digest.go` and `extract.go` and describes the package as "Series identity and audio extraction"; the `fingerprint.go` seam phase 3 added (`Frame`, `Fingerprint`, `Fingerprinter`, `NewFingerprinter`) is missing, the same gap R2-02 closed for `extract.go` · add `fingerprint.go` to the `internal/series` Package Map block and widen the package comment to mention audio fingerprinting |
| R4-01 | minor | 4 | fix | Closed +wip | check 2 · `internal/series/scan.go:345-367`: `frameMatch` guards `Silent` on the nominal aligned frame `b[j]` while the best cosine is taken over `b[j-1..j+1]`, so a silent frame at ±1 supplies the cosine and a silent nominal frame rejects a frame the ±1 alignment would match (clause `scanner.scan.2`, "neither frame is silent"; a throwaway subtest returned a `Score: 1`, `Support: 2` candidate whose every matched cosine came from a silent frame) · skip silent frames inside the `AlignToleranceFrames` loop and guard the compared pair; add a `scanner.scan.2` subtest where a silent frame carries a vector |
| A03 | quality andon | 5 | fix | Closed +wip | `Indexer.Close` does not await the `go i.runCascade` goroutine a websocket disconnect triggers, so the butler cascade writes `suggestions.json` into the test's `t.TempDir()` while the cleanup removes it (`TempDir RemoveAll cleanup: unlinkat .../001: directory not empty`) · `make qa` end pass 2 · `internal/media TestEventStream_ReassemblesFragmentedFrames` · c55ed0e+wip |
| A04 | quality andon | 6 | fix | Closed +wip | `make qa` end of the phase 6 start gates · `internal/media` `TestCascade_TTLExpiry` races its trailing cascade: `waitForCascade` returns on the second butler call while `runCascade` is still storing `suggestions.json` into the test's `t.TempDir()`, and `Indexer.Close` does not await `go i.runCascade` (the A03 root cause, still at `internal/media/index.go:480`), so `TempDir RemoveAll cleanup: unlinkat ...: directory not empty` under host load (loadavg 8.77 on 8 cores) · `make qa` · `internal/media TestCascade_TTLExpiry` · c55ed0e+wip |
| R6-01 | major | 6 | fix | Closed +wip | check 2 · `internal/media/storage/store.go:607-624` and `internal/media/storage/classification.go:310,313`: the store preserves `Skippable` in `Store` (clause `skippablewriter.setskippable.5`, K3) but `UpdateMetadata` (the agent `MetadataManager`) and the classification delegator's `s.store(r.item)` persist a whole `model.Item` captured earlier, so a stale item's `Skippable: nil` erases the stored segments in cache and on disk — `stale, _ := GetItemByID(id)` → `SetSkippable(ids, {id: [0-45 recap]})` → `UpdateMetadata(stale, ...)` leaves `cache=[] disk=[]`, against K3's "only a skippable write changes it" · preserve the stored `Skippable` in `s.store` (store.go:413, which `SetSkippable` never calls) and add a `skippablewriter.setskippable.5` subtest where a metadata update and a re-store of a pre-write item keep the segments |
| R9-01 | minor | 9 | fix | Closed +wip | check 5 · `AGENTS.md:62`: the `internal/agents/tools/` block header still reads "Concierge tool implementations (all satisfy clai's LLMTool interface)" while phase 9 added the skipper's `series_find_repeats.go` (`AGENTS.md:68`) to that directory, so the package map's description of the directory disagrees with what it now holds (the file entry itself is present and accurate) · widen the `tools/` header to cover the skipper's series tools, and keep the phase 10/11 entries under the same header |
| R10-01 | major | 7 | fix | Closed +wip | check 2 · `internal/media/index.go:791`: the route is mounted as `mux.HandleFunc("GET /skippable/{id}", i.skippableHandler())`, so a non-GET request on the indexer mux — and so on the public `/gallery/skippable/{id}` path — never reaches the handler: Go's `ServeMux` has no method mismatch to report because the pre-existing `/` catch-all (`Storage.ListHandlerFunc`) matches the path, and POST/PUT/DELETE/PATCH answer 200 with the paginated store listing instead of the 405 clause `route.getskippable.3` / K2 requires; `TestSkippableHandler_MethodNotAllowed` drives the bare handler so acceptance row 4 never observes the served route · make the mounted route answer 405 for non-GET methods (e.g. also register the method-less `/skippable/{id}` pattern beside the signed `GET /skippable/{id}` one; the handler already answers 405) and prove POST/PUT/DELETE/PATCH through `Indexer.Handler()` |
| A05 | quality andon | 8 | fix | Closed +wip | `internal/media/storage` `Test_startupWriteBatching/flush_on_context_cancel` (`store_test.go:1505`, `unmarshal: unexpected end of JSON input`): the subtest polls `os.Stat` for the persisted item file and reads it at once, while `persistToDisk` (`internal/media/storage/store.go:442`) opens the file with `os.O_CREATE` before truncating and encoding, so a reader that wins the race unmarshals an empty file; subtest and writer are pre-existing (HEAD `c55ed0e`, subtest added 2026-07-22) and untouched by this worklog, green in isolation (`-race -count=10`, `-count=60`) and green on end pass 1, failed once on end pass 2 under host load (loadavg 6.2 on 8 cores) · `make qa` · `internal/media/storage Test_startupWriteBatching/flush_on_context_cancel` · c55ed0e+wip |
| R12-01 | minor | 8 | fix | Closed +wip | check 2/5 · `AGENTS.md:28`: the Package Map's `cmd/serve/frontend/` line still reads `//go:embed vanilla JS SPA (gallery, minigallery, troupe splash, events, SSE client)` and names no skip control, while this phase added the standalone script `cmd/serve/frontend/skippable.js` (embedded by `//go:embed frontend/*` at `cmd/serve/serve.go:34`, driven headless by `frontend_test/skippable.test.js`); the phase's Surprises records AGENTS.md as left untouched, but the repository convention names each new standalone frontend script on that line (commit 54432f9 added "troupe splash" when `troupe.js` landed) and every other phase of this worklog that added code (1-5, 7, 9) updated AGENTS.md in the same phase · add the skip control (`skippable.js`) to the `cmd/serve/frontend/` Package Map line |
| R12-02 | minor | 8 | fix | Closed +wip | check 2 · `phase-8-frontend-skip-control.md:11`: the `Interface` prose says the interface is "Written to ... `cmd/serve/frontend/index.js` (three one-line calls)", but `index.js` holds five one-line calls to the control — `skipControl.load(id)` (1464), `skipControl.update()` three times (1596, 1618, 1620) and `skipControl.click()` (1637) — as the block's own wiring table and the `wiring is one line each` test require; the wiring matches the table, only the parenthetical disagrees with the code · reword the parenthetical to three entry points / five one-line calls |
| R15-01 | minor | 12 | fix | Closed +wip | check 2 · `internal/agents/skipper/skipper.go:192-198` · clause `skipper.analyzeseries.3` says a model, tool or context failure "leaves every annotation untouched" while E4 qualifies the guarantee to "a failure before an accepted write"; the code holds only the qualified reading — a runner that writes a valid set (the writer replaces the whole scan-unit set) and then fails returns an error from `AnalyzeSeries` with the stored segments already replaced, and `## Error management` plus `TestSkipperContract_RunFailure`'s three subtests state and cover only the pre-write case · hold the validated set in `writeRecorder` and call the inner writer only when `runner.Run` returns nil (or amend the clause and the Error management row to E4's "before an accepted write" wording), and add a `RunFailure` subtest where the runner writes and then fails |
| R15-02 | minor | 12 | fix | Closed +wip | check 2 · `phase-12-skipper-agent.md:179-180` and the phase 12 `work` journal line below: the recorded gate result says `make qa` "24 packages ok" while both live `make qa` passes of this review report 25 `ok` packages (`go list ./...` = 27 packages, 2 with no test files); phase 12 added `internal/agents/skipper`, taking the tested packages from 24 to 25 · correct the two Implementation notes rows and the README phase 12 work journal line to 25 packages ok |
| R17-01 | minor | 13 | fix | Closed +wip | check 2 · `AGENTS.md:25-28`: the `cmd/serve` Package Map block enumerates both pre-existing test files (`serve_setup_test.go`, `serve_test.go`) but not the `serve_skipper_test.go` this phase added beside them, and its two function blurbs (`serve.go`: `Flagset, Run (server lifecycle), Help/Describe, startServeRoutine`; `serve_setup.go`: `Setup: instantiates every subsystem via functional options, plus the SeaweedFS supervisor and slivingdoc notebook wiring`) name no skipper wiring although the phase added `startSkipperRuntime` to `serve.go` and `setupSkipper` plus the `seriesRunner` child seam to `serve_setup.go`; the same AGENTS.md edit updated the `internal/agents/skipper` block (`runtime.go`) and the flag convention line, so the map now disagrees with the directory it documents (the gap R1-04, R2-02, R3-01, R9-01 and R12-01 closed for earlier phases) · add `serve_skipper_test.go` to the `cmd/serve` block and name the skipper wiring on the `serve.go` and `serve_setup.go` lines |

## Session journal

- 2026-12-27 · plan · README drafted
- 2026-12-27 · plan · README amended: scan units, extraction policy, phase board, review fixes
- 2026-12-27 · maintainer · README signed
- 2026-12-27 · validate · V1 Not ready · interface unit `go build ./...` (13 interface blocks plus stub repository members): ok · notes: 9
- 2026-12-27 · fix · V1-01, V1-02, V1-03, V1-04 closed · `go build -o kinoview .` ok; `make qa` ok (exit 0); `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok · root journal (baseline and post-fix runs identical)
- 2026-12-27 · validate · V2 Ready · `go build ./internal/...` and `go vet ./internal/...` over the 13 interface blocks (stub repository members): ok; `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` and `node cmd/serve/frontend_test/lab.smoke.js`: ok · notes: 9
- 2026-12-27 · maintainer · interfaces 1-13 signed
- 2026-12-27 · work · phase 1 · A01
- 2026-12-27 · plan · phase 1 re-planned
- 2026-12-27 · validate · V3 Ready · interface unit `go build ./ifacecheck_tmp/...` + `go vet ./ifacecheck_tmp/...` over the 13 interface blocks with stub repository members (model.Item + phase 6 Skippable field, watcher.checkFile, store.loadPersistedItems/Store/SetSkippable, model.ShowSeries/Image, agents.ItemLister, series.extractor): ok, exit 0; `go build -o kinoview .`: exit 0; `node cmd/serve/frontend_test/{cues,engine,splash}.test.js` and `node cmd/serve/frontend_test/lab.smoke.js`: ok; tree/clause/test cross-check script: 13 rows = 13 files, all template sections present, every clause cited by a test row · notes: 10
- 2026-12-27 · maintainer · interfaces 1-13 signed
- 2026-12-27 · maintainer · A01 closed · minor · missed by check 9
- 2026-12-27 · work · phase 1 · A02
- 2026-12-27 · fix · A02 closed · replaced the fixed 50ms admission wait in `internal/media/storage/classification_test.go` `Test_AddToClassificationQueue_dedup_concurrent` with `testboil.CheckTrueWithinTimeout` polling `stored.Load() >= 1` (2s timeout, 10ms poll) and kept the `== 1` assertion · `go build -o kinoview .` ok; `make qa` ok (exit 0, 24 packages ok); `go test ./internal/media/storage -run Test_AddToClassificationQueue_dedup_concurrent -race -count=20 -shuffle=on -timeout=120s` ok; `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok · files: internal/media/storage/classification_test.go
- 2026-12-27 · work · phase 1 Complete
- 2026-12-27 · review · phase 1 round 1 Ready · gates twice in one session, both passes identical: `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/media -run TestShows` ok, `internal/series` contract suite ok, watcher/store identity tests ok · findings: R1-01..R1-04 minor (no reopen)
- 2026-12-27 · fix · R1-01, R1-02, R1-03, R1-04 closed · `go build -o kinoview .` ok; `make qa` ok (exit 0, 24 packages ok, 25 dupl clone groups); `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok; acceptance by name: `go test ./internal/media -run 'TestShows|TestSeriesParserAgreement'` ok, `go test ./internal/series` contract suite ok, watcher/store identity subtests named `item.size.1` and `item.modtime.1` ok · files: internal/model/item.go, internal/media/index_handlers_shows_test.go, internal/media/watcher/watcher_recursive_test.go, internal/media/storage/store_test.go, AGENTS.md
- 2026-12-27 · work · phase 2 Complete · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups) twice; `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0 · files: internal/series/extract.go, internal/series/extract_contract_test.go, internal/series/extract_test.go
- 2026-12-27 · review · phase 2 round 2 Ready · gates twice in one session, both passes identical: `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 91.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/series -run 'TestExtractor|TestDefaultRunner|TestNewExtractor'` 13/13 ok, `-race -count=3 -shuffle=on` ok · findings: R2-01, R2-02 minor (no reopen)
- 2026-12-27 · fix · R2-01, R2-02 closed · `go build -o kinoview .` ok; `make qa` ok (exit 0, 24 packages ok, 25 dupl clone groups, internal/series 91.3% cover); `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok; acceptance by name: `go test ./internal/series -run TestExtractor -v -count=1` ok (subtest `extractor.extract.2 a negative window side clamps to zero and never becomes a full scan`), `-race -count=3 -shuffle=on -timeout=120s` ok · files: internal/series/extract.go, internal/series/extract_contract_test.go, AGENTS.md
- 2026-12-27 · work · phase 3 Complete · `go build -o kinoview .` exit 0; `make qa` exit 0 twice (24 packages ok, 25 dupl clone groups, internal/series 91.0% cover); `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0; contract suite by name: `go test ./internal/series -run 'TestFingerprinterContract_|TestNewFingerprinter_BlankCacheDir' -v -count=1` 10/10 ok, `-race -count=3 -shuffle=on` ok · files: internal/series/fingerprint.go, internal/series/fingerprint_contract_test.go, internal/series/fingerprint_test.go
- 2026-12-27 · review · phase 3 round 3 Ready · gates twice in one session, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 91.0% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/series -run 'TestFingerprinterContract_|TestNewFingerprinter_BlankCacheDir' -v -count=1` 10/10 ok, `-race -count=3 -shuffle=on` ok · findings: R3-01 minor (no reopen)
- 2026-12-27 · fix · R3-01 closed · `go build -o kinoview .` ok; `make qa` exit 0 (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 91.0% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 · files: AGENTS.md
- 2026-12-27 · work · phase 4 Complete · `go build -o kinoview .` exit 0; `make qa` exit 0 twice (24 packages ok, 25 dupl clone groups, internal/series 91.2% cover); `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0; contract suite by name: `go test ./internal/series -run 'TestScannerContract_|TestNewScanner_|TestScanner_ZeroParams' -v -count=1` 17/17 ok, `-race -count=3 -shuffle=on` ok · files: internal/series/scan.go, internal/series/scan_contract_test.go, internal/series/scan_test.go, AGENTS.md
- 2026-12-27 · review · phase 4 round 4 Ready · gates twice in one session, different order, both passes identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 91.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/series -run 'TestScannerContract_|TestNewScanner_|TestScanner_ZeroParams' -v -count=1` 17/17 ok, `-race -count=3 -shuffle=on` ok (fresh seeds 2731 and 9157) · findings: R4-01 minor (no reopen)
- 2026-12-27 · fix · R4-01 closed · `go build -o kinoview .` ok; `make qa` ok (exit 0, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 91.7% cover); `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok; acceptance by name: `go test ./internal/series -run 'TestScannerContract_|TestNewScanner_|TestScanner_ZeroParams' -v -count=1` 17/17 ok, `-race -count=3 -shuffle=on` ok · files: internal/series/scan.go, internal/series/scan_contract_test.go
- 2026-12-27 · work · phase 5 · A03
- 2026-12-27 · fix · A03 closed · replaced the manual fixed-sleep poll in `internal/media/index_eventstream_test.go` (`TestEventStream_ReassemblesFragmentedFrames`, `TestEventStream_SocketErrorTriggersDisconnectCascade`) with `testboil.CheckTrueWithinTimeout` polling that the disconnect cascade finished writing suggestions before `t.TempDir()` cleanup; added an early `ctx.Err()` guard in `cmd/classify/classify.go` `startClassificationStation` so a pre-cancelled context deterministically returns the context error instead of racing `Ready()` (flaked in `make qa`) · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups); `node cmd/serve/frontend_test/cues.test.js` exit 0; `node cmd/serve/frontend_test/engine.test.js` exit 0 (40/40); `node cmd/serve/frontend_test/splash.test.js` exit 0; `node cmd/serve/frontend_test/lab.smoke.js` exit 0; `go test ./internal/media -run TestEventStream -race -count=30 -timeout=120s` exit 0; `go test ./cmd/classify -run TestCommand_startClassificationStation -race -count=100 -timeout=120s` exit 0 · files: internal/media/index_eventstream_test.go, cmd/classify/classify.go
- 2026-12-27 · work · phase 5 Complete · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups, internal/series 92.1% cover); `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0; contract suite by name: `go test ./internal/series -run 'TestFrameRendererContract_|TestNewFrameRenderer_' -v -count=1` 9/9 ok, `-race -count=3 -shuffle=on` ok · files: internal/series/frames.go, internal/series/frames_contract_test.go, internal/series/frames_test.go, AGENTS.md
- 2026-12-27 · review · phase 5 round 5 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/series 92.1% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/series -run 'TestFrameRendererContract_|TestNewFrameRenderer_' -v -count=1` 9/9 ok, `-race -count=3 -shuffle=on` ok (seed 1798377140578865240); `frames.go` 100% statement cover; A03 fix re-verified (`go test ./internal/media -run TestEventStream -race -count=10 -timeout=180s` ok) · findings: none
- 2026-12-27 · work · phase 6 · A04
- 2026-12-27 · fix · A04 closed · made `Indexer.Close` mark the indexer closed and wait for in-flight cascades (`cascadeWG`) so `go i.runCascade` cannot write `suggestions.json` into a removed `t.TempDir()`, and replaced the fixed-sleep poll loops in `internal/media/index_disconnect_test.go` (`waitForCascade`, `waitForButlerIdle`) with `testboil.CheckTrueWithinTimeout`; added `TestIndexerClose_WaitsForInFlightCascade` · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups); `node cmd/serve/frontend_test/cues.test.js` exit 0; `node cmd/serve/frontend_test/engine.test.js` exit 0 (40/40); `node cmd/serve/frontend_test/splash.test.js` exit 0; `node cmd/serve/frontend_test/lab.smoke.js` exit 0; `go test ./internal/media -run 'TestCascade|TestEventStream|TestIndexerClose|TestHandleDisconnect' -race -count=10 -shuffle=on -timeout=240s` exit 0 · files: internal/media/index.go, internal/media/index_handlers.go, internal/media/index_disconnect_test.go
- 2026-12-27 · work · phase 6 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (24 packages ok, 25 dupl clone groups, internal/media/storage 84.1% cover); `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0 (engine 40/40) at start and both end passes; contract suite by name: `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -v -count=1` 9/9 ok, `-race -count=3 -shuffle=on` ok · files: internal/model/skippable.go, internal/model/item.go, internal/agents/interfaces.go, internal/media/storage/skippable.go, internal/media/storage/store.go, internal/media/storage/skippable_contract_test.go, AGENTS.md
- 2026-12-27 · review · phase 6 round 6 Not ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media/storage 83.8%/83.9% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -v -count=1` 9/9 ok, `-race -count=3 -shuffle=on` ok twice · findings: R6-01 major (phase 6 reopened)
- 2026-12-27 · fix · R6-01 closed · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups, internal/media/storage 84.0% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -race -count=3 -shuffle=on -timeout=120s` exit 0 · files: internal/media/storage/store.go, internal/media/storage/skippable_contract_test.go
- 2026-12-27 · review · phase 6 round 7 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media/storage 84.2%/84.0% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/media/storage -run 'TestSkippableWriterContract_' -race -count=3 -shuffle=on` ok twice (10/10 subtests), PreserveOnStore -v ok · findings: none (R6-01 verified resolved; phase 6 stays Complete)
- 2026-12-27 · work · phase 9 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (24 packages ok, 25 dupl clone groups, internal/agents/tools 87.6% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 at start and both end passes; acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesFindRepeatsTool_|TestNewSeriesFindRepeatsTool_' -v -count=1` 8/8 ok, `-race -count=3 -shuffle=on` ok · files: internal/agents/tools/series_find_repeats.go, internal/agents/tools/series_find_repeats_test.go, AGENTS.md
- 2026-12-27 · review · phase 9 round 9 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/tools 87.6% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesFindRepeatsTool_|TestNewSeriesFindRepeatsTool_' -v -count=1` 8/8 ok, `-race -count=3 -shuffle=on` ok twice (fresh seed); `series_find_repeats.go` constructor/Specification/Call/fingerprints 100% cover; phases 3/4 series interfaces unchanged · findings: R9-01 minor (no reopen)
- 2026-12-27 · fix · R9-01 closed · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups, internal/agents/tools 87.6% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `node cmd/serve/frontend_test/engine.test.js` exit 0 (40/40); `node cmd/serve/frontend_test/splash.test.js` exit 0; `node cmd/serve/frontend_test/lab.smoke.js` exit 0 · files: AGENTS.md
- 2026-12-27 · work · phase 7 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (24 packages ok, 25 dupl clone groups, internal/media 84.4% cover); `node cmd/serve/frontend_test/{cues.test.js,engine.test.js,splash.test.js,lab.smoke.js}` exit 0 (engine 40/40) at start and both end passes; acceptance by name: `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1` 7/7 ok, `-race -count=3 -shuffle=on` ok twice · files: internal/media/index_handlers_skippable.go, internal/media/index_handlers_skippable_test.go, internal/media/index.go, AGENTS.md
- 2026-12-27 · review · phase 7 round 10 Not ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media 84.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1` 7/7 ok, `-race -count=3 -shuffle=on` ok twice · findings: R10-01 major (phase 7 reopened)
- 2026-12-27 · fix · R10-01 closed · `go build -o kinoview .` ok; `make qa` ok (exit 0, 24 packages ok, 25 dupl clone groups, internal/media 84.5%); `node cmd/serve/frontend_test/cues.test.js` ok; `node cmd/serve/frontend_test/engine.test.js` ok (40/40); `node cmd/serve/frontend_test/splash.test.js` ok; `node cmd/serve/frontend_test/lab.smoke.js` ok; acceptance `go test ./internal/media -run 'TestSkippableHandler_' -race -count=3 -shuffle=on` ok twice · files: internal/media/index.go, internal/media/index_handlers_skippable.go, internal/media/index_handlers_skippable_test.go
- 2026-12-27 · review · phase 7 round 11 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media 84.2%/84.5% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/media -run 'TestSkippableHandler_' -v -count=1` 7/7 ok, `-race -count=3 -shuffle=on` ok twice · findings: none (R10-01 verified resolved; phase 7 stays Complete)
- 2026-12-27 · work · phase 8 · A05
- 2026-12-27 · fix · A05 closed · replaced the fixed-sleep/early-read polling in `internal/media/storage/store_test.go` `Test_startupWriteBatching` with `testboil.CheckTrueWithinTimeout` polling for a complete JSON item (`waitForPersistedItem`, matching the expected name) so reads never race `persistToDisk`; the dirty-set and post-window subtests now poll their conditions too; added no product change · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `skippable.test.js` exit 0 (11/11); `go test ./internal/media/storage -run Test_startupWriteBatching -race -count=20 -shuffle=on -timeout=120s` exit 0 · files: internal/media/storage/store_test.go
- 2026-12-27 · work · phase 8 Complete · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/media 84.5% cover, internal/media/storage 83.9% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `node cmd/serve/frontend_test/skippable.test.js` exit 0 (11/11, three repeated runs) — end pass 2 gates rerun unedited after A05 closed · files: cmd/serve/frontend/skippable.js, cmd/serve/frontend/index.html, cmd/serve/frontend/index.js, cmd/serve/frontend_test/skippable.test.js
- 2026-12-27 · review · phase 8 round 12 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, gofumpt/staticcheck/vet/fix clean, 25 dupl clone groups, internal/media 84.2% cover both, internal/media/storage 83.7%/83.9% cover, internal/series 92.1% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `node cmd/serve/frontend_test/skippable.test.js` exit 0 (11/11) in each of 8 repeated runs (5 in pass 1, 3 in pass 2); acceptance by name: all 11 test-case rows ran, A05 verified resolved (store_test polls for a complete JSON item) · findings: R12-01, R12-02 minor (no reopen; phase 8 stays Complete)
- 2026-12-27 · fix · R12-01, R12-02 closed · `go build -o kinoview .` exit 0; `make qa` exit 0 (24 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/media 84.5% cover, internal/media/storage 84.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `node cmd/serve/frontend_test/skippable.test.js` exit 0 (11/11) · files: AGENTS.md, worklogs/2026-12-27-series-skippable/phase-8-frontend-skip-control.md
- 2026-12-27 · work · phase 10 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (24 packages ok, 25 dupl clone groups, internal/agents/tools 88.6% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 at start and both end passes; acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesRenderFramesTool_|TestNewSeriesRenderFramesTool_' -v -count=1` 8/8 ok, `-race -count=3 -shuffle=on` ok twice (seed 1798380505040957462) · files: internal/agents/tools/series_render_frames.go, internal/agents/tools/series_render_frames_test.go, AGENTS.md
- 2026-12-27 · review · phase 10 round 13 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/tools 88.6% cover, internal/series 92.1% cover, internal/media/storage 83.9%/84.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 (in both passes, no file modified by gofumpt -w); acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesRenderFramesTool_|TestNewSeriesRenderFramesTool_' -v -count=1` 8/8 ok, `-race -count=3 -shuffle=on` ok twice (fresh seed 1798380635658924924); `series_render_frames.go` functions 90.9-100% cover, 9 clause IDs and 8 test-case rows all present; phases 1-9 interfaces unchanged · findings: none (phase 10 stays Complete)
- 2026-12-27 · work · phase 11 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (24 packages ok, 25 dupl clone groups, internal/agents/tools 89.6% cover, staticcheck/gofumpt/vet/fix clean); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 at start and both end passes; acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesWriteSkippableTool_|TestNewSeriesWriteSkippableTool_' -v -count=1` 41 PASS lines (7 tests, 34 subtests), `-race -count=3 -shuffle=on` ok twice (seeds 1798380912548574003, 1798381021420920966) · files: internal/agents/tools/series_write_skippable.go, internal/agents/tools/series_write_skippable_test.go, AGENTS.md
- 2026-12-27 · review · phase 11 round 14 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 24 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/tools 89.6% cover both, internal/series 92.1% cover both, internal/media/storage 84.0%/84.2% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/tools -run 'TestSeriesWriteSkippableTool_|TestNewSeriesWriteSkippableTool_' -v -count=1` 41 PASS lines (7 tests, 34 subtests), `-race -count=3 -shuffle=on` ok twice; `series_write_skippable.go` functions 88.9-100% cover; phases 1-10 interfaces unchanged · findings: none
- 2026-12-27 · work · phase 12 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 91.7% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 at start and both end passes; acceptance by name: `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v -count=1` 39 PASS lines (11 tests, 28 subtests), `-race -count=3 -shuffle=on` ok twice (seed 1798381554631877612) · files: internal/agents/skipper/skipper.go, internal/agents/skipper/skipper_contract_test.go, internal/agents/skipper/skipper_test.go, internal/agents/interfaces.go, AGENTS.md
- 2026-12-27 · review · phase 12 round 15 Ready · gates twice in one session, different order, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/skipper 91.7% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v -count=1` 39 PASS lines (11 tests, 28 subtests), `-race -count=3 -shuffle=on -timeout=180s` exit 0 (117 PASS, seed 1798381691782359081); phases 1-11 interfaces unchanged · findings: R15-01, R15-02 minor (no reopen; phase 12 stays Complete)
- 2026-12-27 · fix · R15-01, R15-02 closed · the skipper's write is staged in an unexported `writeStager` and handed to the injected `agents.SkippableWriter` only after `runner.Run` returns nil, so a write-then-fail leaves every annotation untouched; added `TestSkipperContract_RunFailure` subtests `write then runner error` and `write then cancelled context`; recorded `make qa` count corrected to 25 packages ok in phase 12 · `go build -o kinoview .` exit 0; `make qa` exit 0 (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 92.0% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v -count=1` 41 PASS lines (11 tests, 30 subtests), `-race -count=3 -shuffle=on -timeout=180s` exit 0 · files: internal/agents/skipper/skipper.go, internal/agents/skipper/skipper_contract_test.go, worklogs/2026-12-27-series-skippable/phase-12-skipper-agent.md
- 2026-12-27 · review · phase 12 round 16 Ready · gates twice in one session, two different random orders, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/skipper 92.0% cover both); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v -count=1` 41 PASS lines (11 tests, 30 subtests) twice, `-race -count=3 -shuffle=on -timeout=180s` exit 0 twice (fresh seed 1798382061204913912); phases 1-11 interfaces unchanged · findings: none (R15-01, R15-02 verified resolved; phase 12 stays Complete)
- 2026-12-27 · work · phase 13 Complete · `go build -o kinoview .` exit 0 (start, end pass 1, end pass 2); `make qa` exit 0 three times (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, internal/agents/skipper 92.3-92.7% cover, cmd/serve 81.9% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 at start and both end passes; acceptance by name: `go test ./internal/agents/skipper -run 'TestRuntime_|TestNewRuntime_Validation' -v -count=1` 28 PASS lines (13 tests, 15 subtests), `-race -count=3 -shuffle=on` ok twice; `go test ./cmd/serve -run 'TestServe_SkipperFlagOffNoRuntime|TestServe_SkipperFlagsRegistered|TestServe_SkipRouteMountedEitherWay' -v -count=1` 5 PASS lines (3 tests, 2 subtests), `-race -count=3 -shuffle=on` ok twice · files: internal/agents/skipper/runtime.go, internal/agents/skipper/runtime_test.go, internal/agents/skipper/runtime_served_test.go, cmd/serve/serve.go, cmd/serve/serve_setup.go, cmd/serve/serve_skipper_test.go, AGENTS.md
- 2026-12-27 · review · phase 13 round 17 Ready · gates twice in one session, two different random orders, both passes unedited and identical: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/skipper 92.3% cover, cmd/serve 81.9% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/skipper -run 'TestRuntime_|TestNewRuntime_Validation' -v -count=1` 28 PASS lines (13 tests, 15 subtests) twice, `-race -count=3 -shuffle=on -timeout=180s` exit 0 twice (fresh seeds, e.g. 1798382948131436465); `go test ./cmd/serve -run 'TestServe_SkipperFlagOffNoRuntime|TestServe_SkipperFlagsRegistered|TestServe_SkipRouteMountedEitherWay' -v -count=1` 5 PASS lines (3 tests, 2 subtests) twice, `-race -count=3 -shuffle=on -timeout=180s` exit 0 twice (fresh seeds, e.g. 1798382951222263795) · findings: R17-01 minor (documentation only; interface token-for-token, real children wired, no golden touched, every Acceptance/Test/Error row mapped; phase 13 stays Complete)
- 2026-12-27 · fix · R17-01 closed · the `cmd/serve` Package Map block in `AGENTS.md` now lists `serve_skipper_test.go` beside the two pre-existing test files and names the skipper wiring on both function blurbs (`serve.go`: `startSkipperRuntime`, the skipper tick loop; `serve_setup.go`: `setupSkipper` wiring the series children over the `seriesRunner` child seam, the factory and the tick runtime); documentation only, no Go or interface change · `go build -o kinoview .` exit 0; `make qa` exit 0 (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, cmd/serve 81.9% cover, internal/agents/skipper 92.3% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0 · files: AGENTS.md, worklogs/2026-12-27-series-skippable/phase-13-skipper-runtime-and-wiring.md
- 2026-12-27 · maintainer · rename editor→skipper · the maintainer asked to rename the agent from "editor" to the literal "skipper" (it only finds and annotates skippable intervals; no media edits). Renamed package `internal/agents/editor` → `internal/agents/skipper`, types `agents.Editor` → `agents.Skipper` and `agents.EditorFactory` → `agents.SkipperFactory`, flags `-editorModel`/`-editorInterval`/`-editorTimeout` → `-skipper`/`-skipperInterval`/`-skipperTimeout`, state path `<configDir>/skipper/state.json`, `series.Params`/`Digest` parameter `EditorVersion` → `SkipperVersion` (digest JSON `skipperVersion`), clause IDs `editor.*`/`editorfactory.*` → `skipper.*`/`skipperfactory.*`, test names, AGENTS.md and all worklog phase files (phase 12/13 files renamed to `phase-12-skipper-agent.md` and `phase-13-skipper-runtime-and-wiring.md`); phase 1, 12 and 13 interface blocks updated in the same edit. Gates: `go build -o kinoview .` exit 0; `make qa` exit 0 (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name: `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation|TestRuntime_|TestNewRuntime_Validation' -v -count=1` 69 PASS lines, `go test ./cmd/serve -run 'TestServe_Skipper|TestServe_SkipRouteMountedEitherWay' -v -count=1` ok · files: internal/agents/skipper/**, internal/agents/interfaces.go, internal/series/{identity.go,digest.go,identity_contract_test.go,scan.go}, internal/model/skippable.go, internal/media/{index.go,index_handlers_skippable.go,index_handlers_skippable_test.go}, internal/agents/tools/{series_render_frames.go,series_write_skippable_test.go}, cmd/serve/{serve.go,serve_setup.go,serve_skipper_test.go}, AGENTS.md, agent_notebook/2026-12-27_skippable-scan-mvp.md, worklogs/2026-12-27-series-skippable/**
- 2026-12-27 · review · phase 12 round 18 Ready · post-rename review of node 12 (`editor`→`skipper`): interface matches the signed blocks token-for-token after gofumpt (`internal/agents/interfaces.go:64-96`, `internal/agents/skipper/skipper.go:30-109`) with no undeclared public member; all 14 clause IDs named by tests through the interface; contract suite runs over `NewFactory`; rename consistent everywhere (flags `-skipper`/`-skipperInterval`/`-skipperTimeout`, state path `<configDir>/skipper/state.json`, `series.SkipperVersion`/JSON `skipperVersion`, AGENTS.md:63-74) and no `editor` left outside this rename journal line · gates twice in one session, two different orders: `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, staticcheck/gofumpt/vet/fix clean, 25 dupl clone groups, internal/agents/skipper 92.7%/92.3% cover, no file rewritten); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name `go test ./internal/agents/skipper -run 'TestSkipperContract_|TestSkipperFactory_|TestNewFactory_Validation' -v -count=1` 41 PASS lines twice, `-race -count=3 -shuffle=on -timeout=180s` exit 0 (seeds 1798386937698212087, 1798387039596881930, 1798387041830174830); one earlier `make qa` at load ~17/8 cores hit the recorded A02 host-saturation flake (internal/media/storage 30s package timeout, untouched package), next two passes green · findings: none
- 2026-12-27 · review · phase 13 round 18 Ready · post-rename review of node 13 (`editor`→`skipper`): interface matches the signed `Interface` block token-for-token after gofmt (`internal/agents/skipper/runtime.go`: `Runtime` with `Tick`/`Run`, `RuntimeOption`, the ten `With…` options, `New`) and `go doc` lists no undeclared public member; real children wired in `setupSkipper` (`series.NewGroup`/`NewExtractor`/`NewFingerprinter`/`NewScanner`/`NewFrameRenderer`, factory, runtime) and driven by `TestRuntime_AcceptedWriteIsServed` and `TestServe_SkipRouteMountedEitherWay`; no golden and no `testdata` touched, the four frontend assertion scripts unedited; all 12 Acceptance, 13 Test cases and 6 Error management rows map to named live tests (28 PASS lines in `internal/agents/skipper`, 5 in `cmd/serve`); rename consistent (flags `-skipper`/`-skipperInterval`/`-skipperTimeout`, state path `<configDir>/skipper/state.json`, `startSkipperRuntime`/`setupSkipper`, `series.SkipperVersion`/JSON `skipperVersion`, AGENTS.md:20-29) with no `editor` left outside this rename journal line; R17-01 verified closed · gates twice in one session, two different random orders (fresh seeds): `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, gofumpt -w rewrote no file, cmd/serve 81.9% cover, internal/agents/skipper 92.3% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name `go test ./internal/agents/skipper -run 'TestRuntime_|TestNewRuntime_Validation' -v -count=1` 28 PASS lines (13 tests, 15 subtests) twice and `-race -count=3 -shuffle=on -timeout=180s` exit 0 twice; `go test ./cmd/serve -run 'TestServe_Skipper|TestServe_SkipRouteMountedEitherWay' -v -count=1` 5 PASS lines twice and `-race -count=3 -shuffle=on -timeout=180s` exit 0 twice · findings: none
- 2026-12-27 · review · phase 1 round 18 Ready · post-rename review of node 1 (`editor`→`skipper`): the written interface matches the signed `Interface` block token-for-token after gofmt — `go doc -all ./internal/series` shows `Digest(unit ScanUnit, p Params, skipperVersion int) string` (`internal/series/identity.go:144`) and no exported member beyond the block plus the phases 2–5 seams, `internal/model/item.go` and `watcher.checkFile`/`store.loadPersistedItems`/`store.Store` match their blocks, digest JSON field `skipperVersion` (`digest.go:25`) and clause `digest.1` doc text agree; all 15 clause IDs named by tests through the interface (group.series.1/2, group.scanunits.1/2/3, defaultparams.1, params.scanmode.1, digest.1/2 via `TestDigestContract_SkipperVersion` among others, newgroup.1, watcher.checkfile.1, store.loadpersisteditems.1, store.store.1, item.size.1, item.modtime.1); contract suite runs over the one real implementation; rename consistent (no `editor` in Go, JS or AGENTS.md outside this journal line and the phase 12/13 rename notes; the digest is stored only as an opaque hex hash so the payload field rename cannot strand state); R1-01, R1-02, R1-03, R1-04 verified still closed · gates twice in one session, two different random orders (pass 1: engine, cues, race, qa, splash, lab, build, accept; pass 2: cues, lab, race, engine, qa, accept, splash, build): `go build -o kinoview .` exit 0 (twice); `make qa` exit 0 (twice, 25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean, no file rewritten, internal/series 92.1% cover); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; acceptance by name `go test ./internal/series -run 'TestGroupContract_|TestDigestContract|TestDefaultParams|TestNewGroup_' -v -count=1` 62 PASS lines both passes (identical test sets), `-race -count=3 -shuffle=on -timeout=180s` exit 0 both passes (fresh seeds, e.g. 1798387418415089189) · findings: none
- 2026-12-27 · maintainer · flag -skipperModel→-skipper · the maintainer pointed out the serve convention names each agent model flag after the agent (`-classifier`, `-recommender`, `-butler`, `-concierge`, `-troupe`); renamed the skipper model flag to `-skipper` (`-skipperInterval` and `-skipperTimeout` unchanged) in `cmd/serve/serve.go`, `cmd/serve/serve_setup.go`, the serve skipper tests, README parameter table and human check, phase 12/13 files and AGENTS.md; the struct field `skipperModel` is unchanged. `go build -o kinoview .` exit 0; `make qa` exit 0 (25 packages ok, 25 dupl clone groups, staticcheck/gofumpt/vet/fix clean); `node cmd/serve/frontend_test/cues.test.js` exit 0; `engine.test.js` exit 0 (40/40); `splash.test.js` exit 0; `lab.smoke.js` exit 0; `go test ./cmd/serve -run 'TestServe_Skipper|TestServe_SkipRouteMountedEitherWay' -v -count=1` 6 PASS lines (4 tests, 2 subtests) · files: cmd/serve/serve.go, cmd/serve/serve_setup.go, cmd/serve/serve_skipper_test.go, AGENTS.md, README.md, phase-12-skipper-agent.md, phase-13-skipper-runtime-and-wiring.md
