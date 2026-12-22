# Why kinoview burns so many tokens (2026-12-22 investigation)

Production data (`~/.config/kinoview/clai/conversations`, 30 days to 2026-12-22):

| Agent | Queries | Total tokens | Cached |
| ----- | ------: | -----------: | -----: |
| troupe-director | 20 | 176.6M | 169.3M |
| troupe-critic | 16 | 133.5M | 126.0M |
| concierge | 78 | 88.4M | 76.0M |
| butler | 355 | 28.8M | 3.4M |
| troupe-role | 56 | 17.9M | 14.5M |
| classifier | 127 | 8.5M | 5.7M |
| subtitleSelector | 95 | 1.0M | 0.2M |

Total 455M tokens, 4.25M completion. The burn is context bloat, not output.

Root causes:

1. **Unbounded tool output in troupe prompts.** One director run (2026-12-21,
   192 messages, 40.3M prompt tokens) had four `rg`/`cat` results totalling
   1.5MB; the largest, `rg hidden=true path=/home/imago ...`, returned 950KB
   because it searched clai's own conversation JSON files. The critic run of
   2026-12-18 (34M prompt tokens) had 2.4MB of tool output, including a 1.7MB
   `rg` over the notebook. Full transcript is resent on each of ~100-190 steps.
2. **Notebook bloat.** 13MB: `NOTES.md` 539KB, `plays/index.json` 342KB, 253
   feedback files, 263 notes, 65 plays. Agents `ls`, `cat`, and `rg` it directly;
   `rg` prints whole minified JSON lines.
3. **Concierge every 6h.** One run cats a 523KB note -> 1.16M prompt tokens.
   Subtitle validation reads `rows_between` for every active suggestion each run.
4. **Butler on ping loop.** Each cascade sends a 161KB media catalog (~40K
   tokens); triggered by every pong timeout (~5 min). On 402 it retries forever.
5. **No effective cap.** `-troupeTokenStoploss` defaults to 0 (off) and only
   gates `spawn_role`; the director/critic own calls are uncapped.

Debug note: `kinoview llm usage` shows troupe runs as `other` because
`classifyAgent` in `cmd/llm/usage.go` has no director/critic/troupe prompts.

## Fix applied (2026-12-22)

- New `internal/agents/filetools` package wraps clai `cat`, `rows_between`,
  `ls` and `rg` with per-result caps (24/24/8/16 KiB) and a shared 256 KiB
  per-run output budget; `rg` drops the `hidden` input and schema property.
- Troupe registry marks those four read tools as bounded file entries; the
  director, spawner and critic build them per run over one shared budget.
  Write tools and perception stay exact clai globs.
- `slivingdoc.ToolGlobs()` now returns only `mcp_slivingdoc*` so a glob can
  never shadow the bounded tools with clai's unbounded built-ins. The
  concierge appends the bounded read tools explicitly (plus write tools when
  the notebook is on).
- `-troupeTokenStoploss` now also maps to clai `agent.WithStoploss` on the
  director, each spawned agent and the critic, so a configured cap wraps up
  the run itself instead of gating only new spawns.
- Troupe notebook pruned (slivingdoc generation 470): 1103 files / 12 MiB ->
  182 files / 0.7 MiB. Kept `bulletin.md`, the newest two plays with trimmed
  `plays/index.json` provenance (index rewritten to only the 2 kept entries),
  recent feedback/criticism, recent director/audit notes, reusable and
  gen 61-62 roles, active assets, and rewrote root `NOTES.md` as a short
  index.