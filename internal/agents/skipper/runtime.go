package skipper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/series"
)

// Runtime owns the skipper tick.
type Runtime interface {
	// Tick examines at most one eligible scan unit and reports which, if any.
	//  (runtime.tick.1) The units are the scan units of the item snapshot, one
	//  per show season, taken from series.Group — the grouping the shows page
	//  serves. A unit is eligible when it holds at least MinEpisodes episodes
	//  and its digest differs from the persisted one. At most one unit is
	//  examined per tick: the first eligible unit after the persisted cursor in
	//  unit order, wrapping to the first when none follows. (E3, R1, R8, S1, S7)
	//  (runtime.tick.2) Fingerprints are ensured for every episode of the unit
	//  before the skipper runs; when fewer than MinEpisodes succeed the skipper is
	//  skipped and the unit's digest is not persisted. (E6, S2)
	//  (runtime.tick.3) The skipper run is bounded by the configured timeout; the
	//  digest and the cursor are persisted only after the run returned nil.
	//  (E4, E3)
	//  (runtime.tick.4) A unit whose run failed stays eligible and the cursor
	//  still moves past it, so unit order is not starved. (E3)
	//  (runtime.tick.5) A unit whose digest equals the persisted digest causes no
	//  skipper run and no model call. (E3)
	//  (runtime.tick.6) The runtime does not scan, render or write: those belong
	//  to the three tools. (E6)
	//  (runtime.tick.7) When the state cannot be persisted after an accepted
	//  write, the annotations stay in place, the digest is not recorded, and the
	//  next tick retries the same unit. (E4)
	Tick(ctx context.Context) (series.ScanUnit, bool, error)

	// Run waits the startup delay, then ticks every interval until ctx is done.
	//  (runtime.run.1) Ticks never overlap; a tick's own timeout applies to its
	//  skipper run, and cancelling ctx stops the loop. (E3)
	Run(ctx context.Context)
}

// runtime is the Runtime implementation; New fills it from the options, and its
// fields belong to the package.
type runtime struct {
	interval       time.Duration
	timeout        time.Duration
	startupDelay   time.Duration
	statePath      string
	items          agents.ItemLister
	group          series.Group
	fp             series.Fingerprinter
	factory        agents.SkipperFactory
	params         series.Params
	skipperVersion int
}

// RuntimeOption configures New.
type RuntimeOption func(*runtime)

// WithInterval sets the tick interval (README: 1h).
//
//	(runtime.withinterval.1) A zero interval is refused by New. (E3)
func WithInterval(d time.Duration) RuntimeOption {
	return func(r *runtime) {
		r.interval = d
	}
}

// WithTimeout sets the per-run timeout (README: 60m).
//
//	(runtime.withtimeout.1) A zero timeout is refused by New. (E4)
func WithTimeout(d time.Duration) RuntimeOption {
	return func(r *runtime) {
		r.timeout = d
	}
}

// WithStartupDelay sets the delay before the first tick (README: 1m).
//
//	(runtime.withstartupdelay.1) Run waits this long before its first tick; zero
//	ticks at once. (E3)
func WithStartupDelay(d time.Duration) RuntimeOption {
	return func(r *runtime) {
		r.startupDelay = d
	}
}

// WithStatePath sets the state file (README: <configDir>/skipper/state.json).
//
//	(runtime.withstatepath.1) An empty path is refused by New. (E3, E4)
func WithStatePath(path string) RuntimeOption {
	return func(r *runtime) {
		r.statePath = path
	}
}

// WithItems sets the item snapshot source.
//
//	(runtime.withitems.1) Every tick reads the units from this source; a nil
//	lister is refused by New. (E3)
func WithItems(lister agents.ItemLister) RuntimeOption {
	return func(r *runtime) {
		r.items = lister
	}
}

// WithGroup sets the series definition: one unit per show season.
//
//	(runtime.withgroup.1) The units of every tick come from this Group, the same
//	grouping the shows page serves; a nil group is refused by New. (R1, R8, S1)
func WithGroup(g series.Group) RuntimeOption {
	return func(r *runtime) {
		r.group = g
	}
}

// WithFingerprinter sets the fingerprinter the runtime ensures before a run.
//
//	(runtime.withfingerprinter.1) A nil fingerprinter is refused by New. (E6)
func WithFingerprinter(fp series.Fingerprinter) RuntimeOption {
	return func(r *runtime) {
		r.fp = fp
	}
}

// WithSkipperFactory sets the factory the runtime binds one skipper with.
//
//	(runtime.withskipperfactory.1) A nil factory is refused by New. (E1)
func WithSkipperFactory(f agents.SkipperFactory) RuntimeOption {
	return func(r *runtime) {
		r.factory = f
	}
}

// WithParams sets the series parameters the digest is computed over.
//
//	(runtime.withparams.1) The digest of a unit is computed over exactly these
//	parameters; without the option it uses series.DefaultParams(). (S7)
func WithParams(p series.Params) RuntimeOption {
	return func(r *runtime) {
		r.params = p
	}
}

// WithSkipperVersion sets the skipper version the digest is computed over
// (README: SkipperVersion 1).
//
//	(runtime.withskipperversion.1) A zero version is refused by New. (S7)
func WithSkipperVersion(v int) RuntimeOption {
	return func(r *runtime) {
		r.skipperVersion = v
	}
}

// New returns the Runtime.
//
//	(newruntime.1) An empty state path, a nil item lister, group, fingerprinter
//	or skipper factory, a zero interval, a zero timeout or a zero skipper version
//	is an error: without them no runtime exists. (E5)
func New(opts ...RuntimeOption) (Runtime, error) {
	r := &runtime{params: series.DefaultParams()}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	if err := r.validate(); err != nil {
		return nil, err
	}
	return r, nil
}

// validate refuses a runtime that cannot tick: the seams a tick reads and the
// three durations must all be set. (newruntime.1)
func (r *runtime) validate() error {
	switch {
	case strings.TrimSpace(r.statePath) == "":
		return errors.New("skipper: new runtime: state path must not be blank")
	case r.items == nil:
		return errors.New("skipper: new runtime: item lister must not be nil")
	case r.group == nil:
		return errors.New("skipper: new runtime: series group must not be nil")
	case r.fp == nil:
		return errors.New("skipper: new runtime: fingerprinter must not be nil")
	case r.factory == nil:
		return errors.New("skipper: new runtime: skipper factory must not be nil")
	case r.interval <= 0:
		return fmt.Errorf("skipper: new runtime: interval must be positive, got %v", r.interval)
	case r.timeout <= 0:
		return fmt.Errorf("skipper: new runtime: timeout must be positive, got %v", r.timeout)
	case r.skipperVersion <= 0:
		return fmt.Errorf("skipper: new runtime: skipper version must be positive, got %d", r.skipperVersion)
	}
	return nil
}

// state is the whole durable runtime state: the cursor, the unit key of the
// last examined unit, and the digest recorded per unit key. (runtime.statefile.1)
type state struct {
	Cursor  string            `json:"cursor"`
	Digests map[string]string `json:"digests"`
}

// readState loads the persisted state. A missing, unreadable or corrupt state
// file is an empty state, never an error: no cursor and no digests.
// (runtime.statefile.1)
func readState(path string) state {
	empty := state{Digests: map[string]string{}}
	raw, err := os.ReadFile(path)
	if err != nil {
		return empty
	}
	var read state
	if err := json.Unmarshal(raw, &read); err != nil {
		return empty
	}
	if read.Digests == nil {
		read.Digests = map[string]string{}
	}
	return read
}

// writeState writes st to path through a temporary file in the same directory
// and a rename, so a reader sees either the previous state or the new one.
// (runtime.statefile.1)
func writeState(path string, st state) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("skipper: encode state: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("skipper: state dir %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".state-*.tmp")
	if err != nil {
		return fmt.Errorf("skipper: state temp file in %q: %w", dir, err)
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(raw)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		os.Remove(name)
		return fmt.Errorf("skipper: write state %q: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("skipper: replace state %q: %w", path, err)
	}
	return nil
}

// Tick examines at most one eligible scan unit and reports which, if any.
//
//	(runtime.tick.1) (runtime.tick.2) (runtime.tick.3) (runtime.tick.4)
//	(runtime.tick.5) (runtime.tick.6) (runtime.tick.7)
func (r *runtime) Tick(ctx context.Context) (series.ScanUnit, bool, error) {
	persisted := readState(r.statePath)
	units := r.group.ScanUnits(r.items.Snapshot())
	unit, ok := r.nextUnit(units, persisted)
	if !ok {
		ancli.Noticef("skipper: no eligible scan unit among %d units", len(units))
		return series.ScanUnit{}, false, nil
	}
	ancli.Noticef("skipper: scanning %q season %d (%d episodes)", unit.ShowName, unit.Season, len(unit.Episodes))
	return unit, true, r.examine(ctx, unit, persisted)
}

// nextUnit returns the first eligible unit after the persisted cursor in unit
// order, wrapping to the first eligible unit when none follows. An unknown
// cursor starts at the first unit of the order. (runtime.tick.1)
func (r *runtime) nextUnit(units []series.ScanUnit, persisted state) (series.ScanUnit, bool) {
	start := cursorIndex(units, persisted.Cursor)
	for offset := 1; offset <= len(units); offset++ {
		unit := units[(start+offset+len(units))%len(units)]
		if r.eligible(unit, persisted) {
			return unit, true
		}
	}
	return series.ScanUnit{}, false
}

// cursorIndex is the position of the cursor unit in units, or -1 when the
// cursor is empty or names a unit the snapshot no longer holds.
func cursorIndex(units []series.ScanUnit, cursor string) int {
	if cursor == "" {
		return -1
	}
	for index, unit := range units {
		if unitKey(unit) == cursor {
			return index
		}
	}
	return -1
}

// eligible reports whether unit can hold a repeat the skipper has not seen: it
// needs at least minEpisodes episodes and a digest other than the persisted
// one. (runtime.tick.1) (runtime.tick.5)
func (r *runtime) eligible(unit series.ScanUnit, persisted state) bool {
	if len(unit.Episodes) < minEpisodes {
		return false
	}
	return persisted.Digests[unitKey(unit)] != series.Digest(unit, r.params, r.skipperVersion)
}

// unitKey names one scan unit in the state file: its show key and its season,
// the two fields the unit order sorts on. (runtime.statefile.1)
func unitKey(unit series.ScanUnit) string {
	return fmt.Sprintf("%s#%d", unit.ShowKey, unit.Season)
}

// examine is the body of one tick for the chosen unit: fingerprints first,
// then the skipper under its timeout, then the state. (runtime.tick.2)
func (r *runtime) examine(ctx context.Context, unit series.ScanUnit, persisted state) error {
	key := unitKey(unit)
	ensured := r.ensureFingerprints(ctx, unit)
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("skipper: tick %q season %d: %w", unit.ShowName, unit.Season, err)
	}
	if ensured < minEpisodes {
		ancli.Warnf("skipper: %q season %d: %d of %d episodes fingerprinted, skipping the model run",
			unit.ShowName, unit.Season, ensured, len(unit.Episodes))
		// Fewer than two episodes fingerprinted: no repeat can be found, so the
		// skipper is skipped and no digest is recorded. The unit stays eligible;
		// the cursor still moves past it so later units are not starved.
		// (runtime.tick.2)
		return r.advance(persisted, key, "")
	}
	if err := r.runSkipper(ctx, unit); err != nil {
		// The unit stays eligible; the cursor still moves past it so unit order
		// is not starved. (runtime.tick.4)
		if advanceErr := r.advance(persisted, key, ""); advanceErr != nil {
			return errors.Join(err, advanceErr)
		}
		return err
	}
	// The digest and the cursor are persisted only after the run returned nil;
	// when that write fails the annotations stay in place, the digest is not
	// recorded and the next tick retries the same unit. (runtime.tick.3,
	// runtime.tick.7)
	if err := r.advance(persisted, key, series.Digest(unit, r.params, r.skipperVersion)); err != nil {
		return err
	}
	ancli.Okf("skipper: %q season %d: run done, digest recorded", unit.ShowName, unit.Season)
	return nil
}

// ensureFingerprints ensures a fingerprint for every episode of unit before the
// skipper runs and returns how many succeeded: a failing episode costs its own
// fingerprint and nothing else. (runtime.tick.2)
func (r *runtime) ensureFingerprints(ctx context.Context, unit series.ScanUnit) int {
	ensured := 0
	for index, ep := range unit.Episodes {
		ancli.Noticef("skipper: fingerprinting %q (%d/%d)", ep.Name, index+1, len(unit.Episodes))
		start := time.Now()
		if _, err := r.fp.Ensure(ctx, ep); err != nil {
			ancli.Warnf("skipper: fingerprint %q of %q season %d failed after %v: %v",
				ep.ID, unit.ShowName, unit.Season, time.Since(start).Round(time.Millisecond), err)
			continue
		}
		ancli.Noticef("skipper: fingerprinted %q (%d/%d) in %v",
			ep.Name, index+1, len(unit.Episodes), time.Since(start).Round(time.Millisecond))
		ensured++
	}
	return ensured
}

// runSkipper binds one skipper to unit and runs it under the configured timeout.
// (runtime.tick.3)
func (r *runtime) runSkipper(ctx context.Context, unit series.ScanUnit) error {
	ed, err := r.factory.Bind(unit)
	if err != nil {
		return fmt.Errorf("skipper: bind %q season %d: %w", unit.ShowName, unit.Season, err)
	}
	ancli.Noticef("skipper: model run for %q season %d (timeout %v)", unit.ShowName, unit.Season, r.timeout)
	runCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	if err := ed.AnalyzeSeries(runCtx); err != nil {
		return fmt.Errorf("skipper: run %q season %d: %w", unit.ShowName, unit.Season, err)
	}
	return nil
}

// advance persists the cursor at key and, when digest is set, the unit's
// digest as well. (runtime.tick.3) (runtime.tick.4) (runtime.tick.7)
func (r *runtime) advance(persisted state, key, digest string) error {
	persisted.Cursor = key
	if digest != "" {
		persisted.Digests[key] = digest
	}
	if err := writeState(r.statePath, persisted); err != nil {
		return fmt.Errorf("skipper: persist runtime state: %w", err)
	}
	return nil
}

// Run waits the startup delay, then ticks every interval until ctx is done.
// The loop is one goroutine, so two ticks never overlap.
//
//	(runtime.run.1) (runtime.withstartupdelay.1)
func (r *runtime) Run(ctx context.Context) {
	if r.startupDelay > 0 {
		ancli.Noticef("skipper: first tick in %v", r.startupDelay)
	}
	if !waitFor(ctx, r.startupDelay) {
		return
	}
	for {
		if _, _, err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			ancli.Warnf("skipper: %v", err)
		}
		ancli.Noticef("skipper: next tick in %v", r.interval)
		if !waitFor(ctx, r.interval) {
			return
		}
	}
}

// waitFor blocks for d and reports whether the wait finished; a done context
// ends it early with false. A non-positive d waits for nothing. (runtime.run.1)
func waitFor(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

var _ Runtime = (*runtime)(nil)
