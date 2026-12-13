package troupe

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
)

// generationCooldown is the hardcoded minimum wall time between two
// generations (decision 13: the cooldown is hardcoded, never a flag, and
// revised from 6h to 24h on 2026-11-01 when the trigger moved from a blind
// ticker to an audience signal). A generation is an expensive swarm: one a
// day is the ceiling, and it is only spent when someone opened the app.
const generationCooldown = 24 * time.Hour

// generationStampFile is the durable cooldown record: the last generation
// start, RFC3339Nano UTC, under <cache>/troupe/. It lives outside the shared
// notebook because the cadence is the server's, not the troupe's content —
// and because the notebook is pulled and committed, never kind to a scratch
// file. Without it the cooldown reset on every restart, so a deploy spent a
// generation on the first page open (2026-11-13: plays 0.23 h apart).
const generationStampFile = "generation.stamp"

// generationIDPrefix distinguishes the generation id the facade stamps into
// the critic's review from the play ids the director authors: g_<UTC> for a
// generation, story_<UTC> for a play. The critic's criticism note names the
// generation it reviewed through this id; the second-precision stamp is
// unambiguous because the hardcoded cooldown (24h, recorded on disk) separates
// generations.
const generationIDPrefix = "g_"

// Troupe is the facade the server talks to: Prepare triggers at most one
// generation (hardcoded cooldown + single-flight) and then runs the critic
// over the generation's outcome; Warm materialises the notebook (no seed, no
// composer); and the served play is always the newest submitted play read
// from disk — there is no in-memory current story, and an empty stage (no
// submitted play) is the signal to investigate, never a generated fallback.
type Troupe struct {
	director *Director
	// critic is the fixed advisory pole: run after a generation with the
	// generation's id and outcome (phase 8). Nil disables the review — the
	// generation runs, nothing comments on it.
	critic   *Critic
	cooldown time.Duration

	// materialise pulls the shared notebook into the worktree — Warm's only
	// job. The serve wiring supplies the slivingdoc pull over the worktree;
	// tests inject a recording fake. Unset, Warm is a no-op.
	materialise func(ctx context.Context) error

	// record is the durable cooldown record's path — the last generation
	// start, loaded at NewTroupe and rewritten by every admitted generation,
	// so a restart keeps the cadence. Empty, the cooldown is in-memory only:
	// the shape every test and a server with no cache dir uses.
	record string

	mu       sync.Mutex
	lastGen  time.Time
	inFlight bool
}

// TroupeOption configures one Troupe.
type TroupeOption func(*Troupe)

// WithGenerationDirector sets the director that runs one generation.
func WithGenerationDirector(d *Director) TroupeOption {
	return func(t *Troupe) { t.director = d }
}

// WithGenerationCritic sets the fixed advisory pole that reviews each
// generation after it runs (phase 8's wiring): Prepare runs the director,
// then the critic with the generation's stamped id and the outcome — the
// submitted play id, or the honest empty stage. Nil leaves the generation
// unreviewed.
func WithGenerationCritic(c *Critic) TroupeOption {
	return func(t *Troupe) { t.critic = c }
}

// WithMaterialise sets how Warm materialises the notebook: serve passes
// the slivingdoc pull over the shared worktree; tests inject a recording
// fake. Unset, Warm materialises nothing.
func WithMaterialise(fn func(ctx context.Context) error) TroupeOption {
	return func(t *Troupe) { t.materialise = fn }
}

// WithGenerationCooldown overrides the hardcoded generation cooldown — a
// test seam, never an operator flag (decision 13).
func WithGenerationCooldown(d time.Duration) TroupeOption {
	return func(t *Troupe) { t.cooldown = d }
}

// WithGenerationRecord persists the last generation start under cacheDir, so
// the cooldown survives a restart: a deploy must never spend a generation.
// Unset, the cooldown is in-memory only.
func WithGenerationRecord(cacheDir string) TroupeOption {
	return func(t *Troupe) { t.record = filepath.Join(cacheDir, "troupe", generationStampFile) }
}

// NewTroupe builds the facade. The director is required; the cooldown
// defaults to the hardcoded generationCooldown.
func NewTroupe(opts ...TroupeOption) (*Troupe, error) {
	t := &Troupe{cooldown: generationCooldown}
	for _, o := range opts {
		o(t)
	}
	if t.director == nil {
		return nil, errors.New("troupe: facade: director can't be nil")
	}
	t.lastGen = t.readRecord()
	return t, nil
}

// readRecord loads the durable cooldown record. An absent or unparseable
// record is no generation yet — a broken file must never lock the stage out.
func (t *Troupe) readRecord() time.Time {
	if t.record == "" {
		return time.Time{}
	}
	data, err := os.ReadFile(t.record)
	if err != nil {
		return time.Time{}
	}
	started, err := time.Parse(time.RFC3339Nano, string(data))
	if err != nil {
		ancli.Errf("troupe: cooldown record %s: %v; treating as no generation yet", t.record, err)
		return time.Time{}
	}
	return started
}

// writeRecord persists the generation start. A write failure is logged, never
// fatal: the in-memory gate still holds for this process, and the next
// restart spending one extra generation beats a silent stage.
func (t *Troupe) writeRecord(started time.Time) {
	if t.record == "" {
		return
	}
	data := []byte(started.UTC().Format(time.RFC3339Nano))
	if err := writeFileAtomic(t.record, data); err != nil {
		ancli.Errf("troupe: cooldown record %s: %v; the cooldown is in-memory only", t.record, err)
	}
}

// Prepare triggers at most one generation: single-flight (a generation
// already in flight refuses new triggers) and the hardcoded cooldown (a
// generation that started recently refuses new triggers). Returns whether a
// generation ran; the generation's outcome — a submitted play or exhaustion
// — is on disk, read back by the play API, never held in memory. When a
// generation ran and the facade has a critic, the critic then reviews the
// generation — the submitted play, or the honest empty stage — outside the
// generation budget (phase 8). An error in the generation itself is logged
// and still counts as a run: the gates guard starts, not outcomes.
func (t *Troupe) Prepare(ctx context.Context, reason string) bool {
	t.mu.Lock()
	if t.inFlight {
		t.mu.Unlock()
		return false
	}
	if since := time.Since(t.lastGen); !t.lastGen.IsZero() && since < t.cooldown {
		t.mu.Unlock()
		ancli.Noticef("troupe: skipping generation (%v, %v left of cooldown)",
			reason, (t.cooldown - since).Truncate(time.Second))
		return false
	}
	started := time.Now()
	t.inFlight = true
	t.lastGen = started
	t.mu.Unlock()
	t.writeRecord(started)

	defer func() {
		t.mu.Lock()
		t.inFlight = false
		t.mu.Unlock()
	}()

	generation := t.generationID(time.Now())

	// A fresh budget per generation: the termination authority bounds one
	// generation, never the accumulated history of many. Without this the
	// hardcoded call max and the token stoploss would be spent permanently
	// after the first few generations, and every later generation would be
	// refused before it starts.
	t.director.ResetBudget()
	outcome, err := t.director.Run(ctx)
	switch {
	case err != nil:
		ancli.Errf("troupe: generation %v failed: %v", reason, err)
	case outcome.Submitted:
		ancli.Okf("troupe: generation %v submitted %s", reason, outcome.PlayID)
	default:
		ancli.Noticef("troupe: generation %v exhausted — nothing submitted; the stage stays empty", reason)
	}
	if t.critic != nil {
		if cerr := t.critic.Run(ctx, generation, outcome); cerr != nil {
			ancli.Errf("troupe: critic: %v", cerr)
		}
	}
	return true
}

// generationID stamps the id the critic's review names: g_<UTC> in the
// compact play-id form. The id is stamped when the generation starts — the
// review is of the run the gates admitted, never of a skipped trigger.
func (t *Troupe) generationID(now time.Time) string {
	return generationIDPrefix + now.UTC().Format("20060102T150405Z")
}

// CooldownLeft reports the wall time left before the gates admit the next
// generation: the full cooldown once one has started (the clock runs from the
// start, matching the durable record), the remainder while it still runs, and
// zero when no generation has ever run. The server's generation loop rests
// exactly this long, so a trigger refused inside the cooldown costs the
// remainder rather than a new cooldown (2026-12-13-rpie-generation-stall).
func (t *Troupe) CooldownLeft() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.lastGen.IsZero() {
		return 0
	}
	left := t.cooldown - time.Since(t.lastGen)
	if left < 0 {
		return 0
	}
	return left
}

// Warm materialises the notebook without authoring content: the shared
// worktree is pulled into place so the troupe starts from the repertoire the
// last generation left. There is no seed and no composer floor — Warm never
// authors anything, and a missing play is an empty stage, the signal to
// investigate, never a generated fallback.
func (t *Troupe) Warm(ctx context.Context) {
	if t.materialise == nil {
		return
	}
	if err := t.materialise(ctx); err != nil {
		ancli.Errf("troupe: warm: materialise notebook: %v", err)
	}
}
