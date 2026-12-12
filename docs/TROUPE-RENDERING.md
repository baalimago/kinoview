# Troupe rendering — volume, light and depth in the frozen grammar

Pitch, 2026-12-12. Status: **P1, P2 and P3 implemented** (2026-12-12).

| Delivered | Where |
| --- | --- |
| `shape.fill` gradient, 2–8 stops with opacity, transparent background | `grammar.go`, `validate.go:validateFill`, `engine.js:fillCss` |
| `ground` plane, scale derived from `y` every frame | `grammar.go:Ground`, `validate.go:validateGround`, `engine.js:groundScale` |
| grammar note, mirror test, director prompt, repeat check | `STAGE.md`, `grammar_test.go:TestSTAGEMirrorsGrammar`, `director.go:VOLUME`, `motion.go:sameGround` |
| a reference set a person looked at | `lab/fixtures/volume_20261212T000000Z.resolved.json` |
| `ground.z`: the ground is a pinhole camera, and the 2D rig is its `z = 0` slice | `grammar.go:Ground`, `engine.js:camera` |
| `spec.geometry`: `quad`, `box`, `prism` solids projected, culled and paint-ordered by the engine | `grammar.go:Solid`, `validate.go:validateSolid`, `engine.js:solidFaces` |
| `light` and `atmosphere`: engine shading and distance haze over solids | `validate.go:validateLight`, `engine.js:shadeSolidPaint` |
| `depthOfField`: a focus line, blurred by distance | `validate.go:validateFocus`, `engine.js:dofBlur` |
| a reference set with one camera, one light and one focus | `lab/fixtures/depth_20261212T120000Z.resolved.json` |

The looked-at frame, 2026-12-12: a dusk sky as one 4-stop linear fill, a sun as
a radial fill with a transparent outer stop, and two instances of one model at
`y 0.90` (derived 0.8) and `y 0.66` (derived 0.4). A 4000 ms tween moves the
near one to `y 0.72` and its scale reads 0.5 at the end — `0.8·(0.72−0.42)/0.48`
— with no scale authored anywhere. No banding in either gradient, and the
depth read survives at 640×360.

## 1. The problem, measured

Production (`rpie`, read 2026-12-12) holds 63 submitted plays and 237 feedback
notes. Twelve plays have been spent since 2026-11-23 on one request:

| Play | Rating | Viewer note |
| --- | --- | --- |
| 11-23 | +1 | change: "I would like to be more 3D everything is very flat right now" |
| 11-29 | -1 | change: "we have multiple stripes" |
| 12-06 | -1 | keep: "Make it 3D" |
| 12-07 | +1 | keep: "the cat is clearly 2D" … "make the cat 3D" |
| 12-07 | -1 | keep: "Good perspective", change: "Make it 3D" |
| 12-08 | -1 | change: "Change 2D to 3D" |
| 12-10 | +1 | keep: "continue trying to make it 3D" |

The grammar cannot answer. Three places say so:

```
internal/agents/troupe/STAGE.md:86   "Flat colour only — no lighting, no gradients."
internal/agents/troupe/validate.go:30 colorRe = ^#[0-9a-fA-F]{6}$
cmd/serve/frontend/engine.js:742      el.style.background = att.shape.color || '#888'
```

So the troupe fakes volume by stacking flat shapes. Measured on the two most
recent sets (luminance steps between the distinct fills of one model):

| Model | Attachments | Distinct colours | Luminance steps |
| --- | --- | --- | --- |
| `ball@1` | 10 | 9 | +22%, +26%, +29%, +31%, +32%, +32%, +37%, +108% |
| `room3d@1` | 31 | 22 | 1%, 3%, 3%, 4%, 5%, 7%, 7%, 10%, 12%, 14%, 26%, 33%, 34%, 50%, 55%, 73%, 115%, 405% |

The steps are uneven by construction, so shading reads as bands. The critic
of 2026-12-10 measured the resulting contrast: every depth cue in that room
sits between 1.17:1 and 1.67:1, and a 22–32% step "reads as a target".

Depth is hand-derived per film, and the law dies with the generation:

| Film | Law the director derived |
| --- | --- |
| road@1 | `half-width(y) = 1.44·(y + 1.6)` |
| pier@1 | `half-width(d) = 2.4·(d + 1.6)` |
| lane@1 | `H(d) = 2.6·(d + 1.6)` |
| room3d@1 | `scale ∝ (feet_y - 0.660)` |
| room3d@1 (successor) | `scale ∝ 1/(y - 0.275)` |

Nothing carries a law forward, so the same film authored a 1.45× scale where its
own floor allowed 1.00×.

## 2. What "3D" needs, in verbs

| The viewer's request | Missing verb | Engine cost | Risk on armv7 |
| --- | --- | --- | --- |
| smooth shading, no "stripes" | `shape.fill` gradient | paint once, no per-frame work | none |
| "a cat walking around in a 3D room" | a declared ground plane; `scale` derived from `y` | one multiply per instance per frame | none |
| one light that does not spin with the prop | none — **deferred**: a gradient paints in its element's local box and rotates with the rig (`engine.js:840,849,1118`) | per-frame repaint, which the floor forbids | high |
| distance reads at a glance | atmospheric haze | colour mix sampled at build time, so it can only serve a static `y` | none |
| focus separation | defocus | `filter: blur()` per element per frame | medium |

The engine floor is fixed: ES5, CSS divs, Chromium 53 on webOS 4.x, animated by
transform and opacity only (`engine.js:1-20`). The pitch stays inside it.

The plan below ran in three phases. Four independent reviewers (2026-12-12) cut
the camera, the haze and the defocus out of the first release; §7 records what
they found and why each one moved, and P3 is where they came back.

## 3. The proposal, three phases

### P1 — gradient fill (the whole of "no stripes")

`shape` accepts exactly one of `color` or `fill`:

```json
{ "type": "linear", "angle": 20,
  "stops": [ { "at": 0, "color": "#22304a" },
             { "at": 1, "color": "#6d8fb8", "opacity": 0.8 } ] }
{ "type": "radial", "at": [0.35, 0.3], "r": 0.7, "stops": [ … ] }
```

| Rule | Where |
| --- | --- |
| 2–8 stops, `at` strictly ascending in 0–1, `color` is `#rrggbb`, `opacity` optional 0–1 | `validate.go` |
| `color` and `fill` together is refused (one authority for a fill) | `validate.go` |
| `angle` in degrees, CSS convention; `radial` needs `at` and `r` | `validate.go` |
| a `fill` paints over `background-color: transparent`, so stop opacity composites with the scene | `engine.js` `buildAttachmentEl` |
| the shape structs gain the field, or `decodeStrict` refuses every new note | `grammar.go` |

The transparent background is the corrected rule, not a detail: an opaque
fallback under a gradient composites the stops against that colour, so an
`opacity: 0.8` stop reads as 0.96 or 1.0 and the glow it was authored for never
appears. Measured in Chromium 2026-12-12 (`a` = opaque under a transparent
gradient renders `#000000` over a green scene; `b` = transparent shows the
scene). A gradient the browser rejects falls back to the first stop as
`background-color`, which is a different code path and must be tested as one.

Gradients are **attachment-local**: a highlight painted into a rotating bone
rotates with it. Stage-fixed lighting needs a paint update per frame and is
deferred (§7, F1).

Cost: about 60 validator lines, 40 engine lines, one `STAGE.md` section, eight
engine tests. Deleting the hand bands from `room3d@1` and `ball@1` removes 20 of
31 and 8 of 10 attachments.

### P2 — one ground plane, one derived scale

An optional play-level ground, fitted by three numbers:

```json
"ground": { "horizon": 0.42, "at": 0.90, "scale": 0.80 }
```

The law is the pinhole projection of a flat floor, not a fit: for a camera at
height `h` with focal length `f`, a ground point at distance `z` lands
`y - horizon = f·h/z` and its on-screen size is `s ∝ 1/z`, so `s = k·(y -
horizon)`. Three numbers pin `k`: an instance standing at `y = at` renders at
`scale`. Every other `y` follows.

```
scale(y) = scale_at · (y - horizon) / (at - horizon)
```

On a grounded stage an instance that leaves out `scale` stands on the floor: the
engine recomputes its scale from the interpolated `y` on each frame
(`engine.js:960-971`, `:1118`), and a tween on it refuses `to.scale`. An
instance that states a scale floats and keeps it — a sky, a moon, a floor that
reaches past the horizon. The troupe authors `y`, as it does today, and
the ramp can no longer skate: `cat@10` at `y 0.90 → 0.778` derives
`0.80 → 0.597` from one law, where the same walk was hand-written as
`0.71 → 0.23` and as `1.45×` in two successive films.

The instance origin is the ground contact by convention, and that convention is
already true of the submitted plays (their `y` is the feet line). The
acceptance test pins it: a foot landmark stays on its `y` line across a walk.

| Seam the phase must also close | Where |
| --- | --- |
| `beside`/`off` tween targets synthesize `y`; on a grounded stage they must preserve depth instead of jumping it | `engine.js:974-997` |
| the repeat check compares motion without knowing which entries were derived | `internal/agents/troupe/motion.go` |
| `scale` absent must be distinguishable from `scale: 0` | `grammar.go:466-474` |

Cost: about 30 validator lines, 25 engine lines (`poseFor`), six tests, plus the
three seam fixes above. No resolver change: these are numbers inside `spec`.

### P3 — a camera with depth, solids, one light and a focus

§7 F3 held haze and defocus back because each sampled depth once at build while
P2 animates `y`. P3 answers it by making depth a declared number instead:

| Rule | Where |
| --- | --- |
| `ground.z` states how far the `at` line lies, in camera heights. The focal length is `f = span·z`, one model unit spans `k = 0.1·scale/span` camera heights, and an instance at `y` sits at depth `ζ = f/(y − horizon)` | `engine.js:camera`, `instanceWorld` |
| a model point `(x, y, z)` lands at `x' = 0.5 + f(X + kx)/(aspect·(ζ + kz))`, `y' = horizon + f(1 + ky)/(ζ + kz)`; the 2D rig is exactly the `z = 0` slice, which the engine test pins | `engine.js:projectPoint`, `engine_test.js` |
| `geometry` holds `quad` (four corners), `box` (`at`+`size`) and `prism` (`at`+`r`+`h`+`sides`); a closed solid culls the faces that point away, a quad is two-sided | `engine.js:solidFaces`, `validate.go:validateSolid` |
| a surface crossing the near plane is cut, never dropped | `engine.js:clipNear` |
| paint order is far to near by each face's **farthest** corner: a floor reaches the horizon, so its average depth would put it over the props that stand on it | `engine.js:buildWorld` |
| the set and the actors share one depth order: each face and each instance takes a `z-index` from the stage's farthest depth, so a prop nearer than an actor paints over it, and a nearer actor paints over a farther one whatever order the play lists them in | `engine.js:depthLayer`, `layerInstance` |
| `light` {az, el, ambient} shades at `ambient + (1−ambient)·|n·l|` and `atmosphere` {color, density} mixes by `1 − exp(−density·ζ)`, both at build | `engine.js:shadeSolidPaint` |
| `depthOfField` {at, range, blur} keeps the feet line `at` sharp and blurs a surface by `blur·min(1, |ζ − ζf|/(range·ζf))` px. The set is blurred once at build; an actor is re-focused from its own feet line only when that line moves | `engine.js:dofBlur`, `focusInstance` |

Depth is still declared, not measured per frame for the set: geometry is placed
once from the instance's authored `x`/`y` and does not follow a tween, so a set
piece cannot be walked. An actor's depth follows its tweened `y`, which is what
gives it its scale and its defocus.

Known limits, recorded rather than hidden:

- **One number per surface orders the whole stage.** A long table and a short
  actor at its far end compare the table's farthest corner with the actor's
  feet, so the actor wins when it should be behind the table's near end. The
  painter's algorithm cannot split a surface; keep props short, or split them.
- **Per-face blur shows seams.** Two adjacent faces of one wall defocus as two
  divs, so their shared edge can read as a line. Below about 3 px it does not.
- **No armv7 frame budget for defocus.** A `filter` is a paint, never an
  animation, and the set pays it once; but a walk that moves an actor's feet
  line repaints that actor every frame it moves ≥ 0.2 px. Measure before the
  troupe leans on it in a 60 s play.

## 4. Backward compatibility

Both phases are additive. The 63 persisted plays carry `color` and no
`ground`, so they render exactly as today. No asset version bump is needed: the
envelope is unchanged and the additions are optional fields with defaults.

## 5. Acceptance

| Check | Measure |
| --- | --- |
| Engine unit tests (Node) | a `fill` serialises a gradient and leaves `background-color` transparent; a rejected gradient falls back to the first stop; `scale(y)` matches `scale_at·(y-horizon)/(at-horizon)` at three heights and at the horizon |
| Validator tests (Go) | each refusal above, table-driven; `decodeStrict` still accepts the 63 legacy shapes; `TestSTAGEMirrorsGrammar` names `fill`, `linear`, `radial`, `ground`, `depthOfField` |
| P3 engine tests (Node) | a quad at `z 0` lands on the rig pixel; a far face shrinks and lifts; a closed solid culls; one light shades; haze washes; a floor lies under the props that stand on it; a face off the focus line blurs and an actor that walks away defocuses |
| A frame a person looked at | three frames of one converted set at 1280×720, at phone width and at TV size. No automated test in this repository reads pixels, so appearance stays unverified until someone looks |
| Prod, after three generations | a converted shading set is one gradient where it was N bands; no grounded instance carries a `scale` tween |

## 6. Risks

| Risk | Mitigation |
| --- | --- |
| Nobody can see the result: perception has failed for 34 generations ("Target crashed", "Session not found") | the new verbs are arithmetic, checked by engine tests and the validator, not by a screenshot |
| armv7 cannot hold a filter pass per element | defocus is deferred until a frame budget is measured |
| Grammar bloat slows the director | one worked example per verb in `STAGE.md`, and the engine test asserts the note mirrors the vocabulary |
| The troupe keeps its old habits | the validator refuses `color` with `fill`, so a half-converted model fails loudly |
| A grounded stage contradicts the play's own tween targets | `beside`/`off` gain depth semantics before P2 ships |

## 7. What the review changed

Four reviewers (principal-engineer, falsifier, seams, ux-design) read this
pitch on 2026-12-12. Every finding below was confirmed against the code, and
the one marked *pixel* was reproduced in Chromium.

| # | Finding | Confirmed by | Correction |
| --- | --- | --- | --- |
| F1 | a gradient paints in the element's local box, so "stage-fixed light" was a false promise | 4 | the promise is deleted; gradients are attachment-local |
| F2 | the camera example was uncalibrated (`scale 32` at `z 3.2` gives a 10× instance, one model unit = the stage height) | 3 | the camera is replaced by the three-number ground law |
| F3 | haze and defocus sampled depth at build time while `z` animated | 4 | both are deferred with their preconditions |
| F4 | the haze formula reached 1, not the claimed 0.85, and a mix cap cannot promise a contrast ratio | 4 | the claim is deleted with the phase |
| F5 | an opaque `background-color` under a gradient destroys stop opacity | 4 | the background is transparent; *pixel* |
| F6 | depth did not determine paint order | 2 | a camera `z` is deferred until ordering is specified |
| F7 | `beside`/`off`, `motion.go` and strict decoding are seams the plan did not name | 2 | listed in P2, plus the `grammar.go` field in P1 |
| F8 | attachment counts and a 5% luminance rule cannot prove a picture reads | 3 | replaced by one inspected set, and the arithmetic tests say so |

## 8. The question the review left open

Gradients shade a shape; they do not light an animal. A cat given a gradient on
its body paths reads as a banded cat made smooth, not as a lit one. The troupe
can already bind a second attachment to the same bone, and that overlay is how
the ball faked a highlight; nobody has tried it on the cat. So the order is:
ship P1, convert the cat, look at one frame, and decide from that frame whether
a cat needs a shading mechanism of its own. All four reviewers agreed that a
new verb cannot be chosen before that frame exists.