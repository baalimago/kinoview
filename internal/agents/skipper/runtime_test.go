package skipper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/testboil"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// testSkipperVersion is the README SkipperVersion the runtime digests over.
const testSkipperVersion = 1

// captureStdout runs fn and returns everything it wrote to os.Stdout, the sink
// of the ancli progress lines.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	old := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	os.Stdout = writer
	defer func() { os.Stdout = old }()
	fn()
	if err := writer.Close(); err != nil {
		t.Fatalf("close the pipe writer: %v", err)
	}
	raw, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read the pipe: %v", err)
	}
	return string(raw)
}

// episodeFile is one video item the series group parses as an episode of a show
// season.
func episodeFile(show string, season, episode int) model.Item {
	name := fmt.Sprintf("%s S%02dE%02d.mkv", show, season, episode)
	return model.Item{
		ID:       fmt.Sprintf("%s-s%02de%02d", strings.ToLower(show), season, episode),
		Name:     name,
		Path:     "/media/" + name,
		MIMEType: "video/x-matroska",
		Size:     int64(1000 + episode),
		ModTime:  time.Unix(1700000000, 0).UTC(),
	}
}

// seasonEpisodes is one show season's item snapshot: one episode per number
// from 1 to count.
func seasonEpisodes(show string, season, count int) []model.Item {
	items := make([]model.Item, 0, count)
	for episode := 1; episode <= count; episode++ {
		items = append(items, episodeFile(show, season, episode))
	}
	return items
}

// snapshotLister is the item snapshot source of the runtime tests: it serves one
// snapshot, counts its reads and calls onRead on each one, so a tick is visible
// from outside the runtime.
type snapshotLister struct {
	mu     sync.Mutex
	items  []model.Item
	reads  int
	onRead func()
}

func (l *snapshotLister) Snapshot() []model.Item {
	l.mu.Lock()
	l.reads++
	hook := l.onRead
	l.mu.Unlock()
	if hook != nil {
		hook()
	}
	return l.items
}

// readCount is how many ticks asked for the snapshot.
func (l *snapshotLister) readCount() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reads
}

// bindRecorder wraps an SkipperFactory and records the units it bound, so a
// scripted run can write a valid set for the unit under examination.
type bindRecorder struct {
	inner agents.SkipperFactory

	mu    sync.Mutex
	units []series.ScanUnit
}

func (b *bindRecorder) Bind(unit series.ScanUnit) (agents.Skipper, error) {
	b.mu.Lock()
	b.units = append(b.units, unit)
	b.mu.Unlock()
	return b.inner.Bind(unit)
}

// bound returns every unit the runtime bound a skipper to, in bind order.
func (b *bindRecorder) bound() []series.ScanUnit {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]series.ScanUnit(nil), b.units...)
}

// last is the unit of the most recent bind.
func (b *bindRecorder) last() series.ScanUnit {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.units) == 0 {
		return series.ScanUnit{}
	}
	return b.units[len(b.units)-1]
}

// partialFingerprinter fails the episodes it is told to and answers the rest
// through inner: the extractor of one episode can fail while the others
// fingerprint. (S2)
type partialFingerprinter struct {
	inner  series.Fingerprinter
	failed map[string]error
}

func (p partialFingerprinter) Ensure(ctx context.Context, ep series.Episode) (series.Fingerprint, error) {
	if err, ok := p.failed[ep.ID]; ok {
		return series.Fingerprint{}, err
	}
	return p.inner.Ensure(ctx, ep)
}

// runtimeHarness is one runtime under test with the seams behind it.
type runtimeHarness struct {
	rt        Runtime
	runner    *scriptedRunner
	series    *fakeSeries
	writer    *fakeWriter
	bindings  *bindRecorder
	lister    *snapshotLister
	statePath string
	params    series.Params
}

// harnessConfig is what one runtime test varies over the fixed harness: the
// snapshot, the run script, the fingerprinter, the params and the runtime's own
// options, which are applied last so a test overrides any default.
type harnessConfig struct {
	items     []model.Item
	script    func(ctx context.Context, set runToolSet, bindings *bindRecorder) error
	fp        series.Fingerprinter
	params    *series.Params
	statePath string
	options   []RuntimeOption
}

// newRuntimeHarness builds one runtime over the fixed seams: the real series
// group, the real skipper factory and a scripted run in place of the model.
func newRuntimeHarness(t *testing.T, cfg harnessConfig) runtimeHarness {
	t.Helper()
	dir := t.TempDir()
	statePath := cfg.statePath
	if statePath == "" {
		statePath = filepath.Join(dir, "skipper", "state.json")
	}
	h := runtimeHarness{
		series:    &fakeSeries{},
		writer:    &fakeWriter{},
		bindings:  &bindRecorder{},
		lister:    &snapshotLister{items: cfg.items},
		statePath: statePath,
		params:    series.DefaultParams(),
	}
	if cfg.params != nil {
		h.params = *cfg.params
	}
	script := cfg.script
	if script == nil {
		script = noTools
	}
	h.runner = &scriptedRunner{script: func(ctx context.Context, set runToolSet) error {
		return script(ctx, set, h.bindings)
	}}
	factory, err := NewFactory(
		WithModel("vision-model"),
		WithConfigDir(filepath.Join(dir, "clai")),
		WithSeries(h.series, h.series, h.series),
		WithWriter(h.writer),
		WithRunner(h.runner),
	)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	h.bindings.inner = factory

	fp := cfg.fp
	if fp == nil {
		fp = h.series
	}
	opts := []RuntimeOption{
		WithInterval(time.Hour),
		WithTimeout(5 * time.Second),
		WithStartupDelay(0),
		WithStatePath(h.statePath),
		WithItems(h.lister),
		WithGroup(series.NewGroup()),
		WithFingerprinter(fp),
		WithSkipperFactory(h.bindings),
		WithParams(h.params),
		WithSkipperVersion(testSkipperVersion),
	}
	opts = append(opts, cfg.options...)
	rt, err := New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	h.rt = rt
	return h
}

// tick runs one tick of the harness's runtime.
func (h runtimeHarness) tick(t *testing.T) (series.ScanUnit, bool, error) {
	t.Helper()
	return h.rt.Tick(context.Background())
}

// digests returns the digests the runtime has persisted.
func (h runtimeHarness) digests() map[string]string {
	return readState(h.statePath).Digests
}

// noTools answers one model run without calling any tool: the run ends with no
// accepted write, so the skipper returns an error.
func noTools(context.Context, runToolSet, *bindRecorder) error {
	return nil
}

// writeBoundSet answers one run by writing a recap segment on every episode of
// the unit the factory last bound.
func writeBoundSet(_ context.Context, set runToolSet, bindings *bindRecorder) error {
	return writeSet(set, episodeIDs(bindings.last()))
}

// writeSet calls series_write_skippable once with a recap segment (0-45 s) on
// every id, the whole annotation set of the unit.
func writeSet(set runToolSet, ids []string) error {
	episodes := make([]any, 0, len(ids))
	for _, id := range ids {
		episodes = append(episodes, map[string]any{
			"itemId": id,
			"segments": []any{
				map[string]any{"startSec": 0.0, "endSec": 45.0, "kind": string(model.SkippableRecap)},
			},
		})
	}
	_, err := set.call(writeToolName, models.Input{"episodes": episodes})
	return err
}

// episodeIDs is the episode ids of one scan unit, in unit order.
func episodeIDs(unit series.ScanUnit) []string {
	ids := make([]string, 0, len(unit.Episodes))
	for _, ep := range unit.Episodes {
		ids = append(ids, ep.ID)
	}
	return ids
}

// TestRuntime_CursorWraps proves (runtime.tick.1), E3, R1, R8, S1: one tick
// examines at most one unit, in unit order after the persisted cursor, and the
// fourth tick wraps to the first.
func TestRuntime_CursorWraps(t *testing.T) {
	items := append(seasonEpisodes("Alpha", 1, 2), seasonEpisodes("Alpha", 2, 2)...)
	items = append(items, seasonEpisodes("Beta", 1, 2)...)
	// The run accepts no write, so every unit stays eligible and the only thing
	// that moves the examination along is the persisted cursor.
	h := newRuntimeHarness(t, harnessConfig{items: items})

	want := []struct {
		show   string
		season int
	}{
		{show: "alpha", season: 1},
		{show: "alpha", season: 2},
		{show: "beta", season: 1},
		{show: "alpha", season: 1},
	}
	for tick, wantUnit := range want {
		unit, examined, err := h.tick(t)
		if err == nil {
			t.Fatalf("tick %d returned no error: the run accepted no write", tick+1)
		}
		if !examined {
			t.Fatalf("tick %d examined no unit, want %s season %d", tick+1, wantUnit.show, wantUnit.season)
		}
		if unit.ShowKey != wantUnit.show || unit.Season != wantUnit.season {
			t.Errorf("tick %d examined %q season %d, want %q season %d",
				tick+1, unit.ShowKey, unit.Season, wantUnit.show, wantUnit.season)
		}
		if got := len(h.bindings.bound()); got != tick+1 {
			t.Errorf("tick %d left %d skippers bound, want one per tick", tick+1, got)
		}
	}
}

// TestRuntime_OneEpisodeUnitNotEligible proves (runtime.tick.1): a season
// holding fewer than MinEpisodes episodes is never examined, however fresh its
// digest is.
func TestRuntime_OneEpisodeUnitNotEligible(t *testing.T) {
	h := newRuntimeHarness(t, harnessConfig{
		items:  seasonEpisodes("Alpha", 1, 1),
		script: writeBoundSet,
	})
	unit, examined, err := h.tick(t)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if examined {
		t.Errorf("tick examined %q season %d, want nothing: one episode holds no repeat",
			unit.ShowKey, unit.Season)
	}
	if got := len(h.bindings.bound()); got != 0 {
		t.Errorf("the runtime bound %d skippers, want none", got)
	}
	if got := h.lister.readCount(); got != 1 {
		t.Errorf("the tick read the snapshot %d times, want 1", got)
	}
}

// TestRuntime_SecondTickSkips proves (runtime.tick.5), E3: a unit whose digest
// equals the persisted one costs zero skipper runs and zero model calls.
func TestRuntime_SecondTickSkips(t *testing.T) {
	h := newRuntimeHarness(t, harnessConfig{
		items:  seasonEpisodes("Alpha", 1, 2),
		script: writeBoundSet,
	})

	unit, examined, err := h.tick(t)
	if err != nil {
		t.Fatalf("first tick: %v", err)
	}
	if !examined || unit.ShowKey != "alpha" {
		t.Fatalf("first tick examined %q, want alpha", unit.ShowKey)
	}
	if got := len(h.writer.accepted()); got != 1 {
		t.Fatalf("first tick accepted %d writes, want 1", got)
	}
	if got := len(h.runner.recorded()); got != 1 {
		t.Fatalf("first tick ran the skipper %d times, want 1", got)
	}

	unit, examined, err = h.tick(t)
	if err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if examined {
		t.Errorf("second tick examined %q season %d, want nothing: the digest is unchanged", unit.ShowKey, unit.Season)
	}
	if got := len(h.runner.recorded()); got != 1 {
		t.Errorf("second tick ran the skipper %d times in total, want 1: no model call", got)
	}
	if got := len(h.bindings.bound()); got != 1 {
		t.Errorf("second tick bound %d skippers in total, want 1", got)
	}
	if got := len(h.writer.accepted()); got != 1 {
		t.Errorf("second tick left %d accepted writes, want 1", got)
	}
}

// TestRuntime_FewFingerprintsSkip proves (runtime.tick.2), E6, S2: when fewer
// than two fingerprints succeed the skipper is skipped, no digest is recorded and
// the tick still reports the unit examined.
func TestRuntime_FewFingerprintsSkip(t *testing.T) {
	items := seasonEpisodes("Alpha", 1, 2)
	h := newRuntimeHarness(t, harnessConfig{
		items:  items,
		script: writeBoundSet,
		fp: partialFingerprinter{
			inner:  &fakeSeries{},
			failed: map[string]error{items[1].ID: errors.New("ffmpeg exited 1")},
		},
	})

	unit, examined, err := h.tick(t)
	if err != nil {
		t.Fatalf("tick with one failed fingerprint: %v", err)
	}
	if !examined || unit.ShowKey != "alpha" || unit.Season != 1 {
		t.Errorf("tick examined %q season %d (examined=%v), want the alpha season 1 unit",
			unit.ShowKey, unit.Season, examined)
	}
	if got := len(h.bindings.bound()); got != 0 {
		t.Errorf("the runtime bound %d skippers, want none: fewer than two fingerprints", got)
	}
	if got := len(h.runner.recorded()); got != 0 {
		t.Errorf("the skipper ran %d times, want none", got)
	}
	if got := len(h.writer.accepted()); got != 0 {
		t.Errorf("the writer accepted %d sets, want none", got)
	}
	if got := h.digests(); len(got) != 0 {
		t.Errorf("digests %v recorded, want none", got)
	}
}

// TestRuntime_FailedUnitDoesNotStarve proves (runtime.tick.3) and
// (runtime.tick.4), E4: a failed run records no digest, leaves the unit
// eligible and still moves the cursor past it.
func TestRuntime_FailedUnitDoesNotStarve(t *testing.T) {
	items := append(seasonEpisodes("Alpha", 1, 2), seasonEpisodes("Beta", 1, 2)...)
	runFailed := errors.New("the model run failed")
	h := newRuntimeHarness(t, harnessConfig{
		items: items,
		script: func(ctx context.Context, set runToolSet, bindings *bindRecorder) error {
			if bindings.last().ShowKey == "alpha" {
				return runFailed
			}
			return writeBoundSet(ctx, set, bindings)
		},
	})

	unit, examined, err := h.tick(t)
	if !errors.Is(err, runFailed) {
		t.Fatalf("first tick error = %v, want the run error %v", err, runFailed)
	}
	if !examined || unit.ShowKey != "alpha" {
		t.Fatalf("first tick examined %q (examined=%v), want alpha", unit.ShowKey, examined)
	}
	if got := h.digests(); len(got) != 0 {
		t.Fatalf("digests %v recorded after a failed run, want none", got)
	}
	if got := readState(h.statePath).Cursor; got != "alpha#1" {
		t.Errorf("cursor = %q after the failed run, want alpha#1: the cursor still moves past it", got)
	}

	unit, examined, err = h.tick(t)
	if err != nil {
		t.Fatalf("second tick: %v", err)
	}
	if !examined || unit.ShowKey != "beta" {
		t.Errorf("second tick examined %q (examined=%v), want beta: the failing unit must not starve it",
			unit.ShowKey, examined)
	}
	digests := h.digests()
	if _, ok := digests["beta#1"]; !ok {
		t.Errorf("digests %v miss beta#1 after its accepted run", digests)
	}
	if _, ok := digests["alpha#1"]; ok {
		t.Errorf("digests %v hold alpha#1, want the failed unit still unrecorded", digests)
	}

	unit, examined, err = h.tick(t)
	if !errors.Is(err, runFailed) {
		t.Errorf("third tick error = %v, want the failing unit re-examined", err)
	}
	if !examined || unit.ShowKey != "alpha" {
		t.Errorf("third tick examined %q (examined=%v), want alpha again: it is still eligible",
			unit.ShowKey, examined)
	}
}

// TestRuntime_StateWriteFailureRetries proves (runtime.tick.7),
// (runtime.statefile.1), E4: when the state cannot be persisted after an
// accepted write, the annotations stay, no digest is recorded and the next tick
// retries the same unit.
func TestRuntime_StateWriteFailureRetries(t *testing.T) {
	h := newRuntimeHarness(t, harnessConfig{
		items:  seasonEpisodes("Alpha", 1, 2),
		script: writeBoundSet,
	})
	stateDir := filepath.Dir(h.statePath)
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatalf("create state dir: %v", err)
	}
	if err := os.Chmod(stateDir, 0o555); err != nil {
		t.Fatalf("make state dir read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(stateDir, 0o755) })

	unit, examined, err := h.tick(t)
	if err == nil {
		t.Fatal("tick returned no error although the state could not be written")
	}
	if !examined || unit.ShowKey != "alpha" {
		t.Fatalf("tick examined %q (examined=%v), want alpha", unit.ShowKey, examined)
	}
	accepted := h.writer.accepted()
	if len(accepted) != 1 {
		t.Fatalf("the writer accepted %d sets, want 1: the write came before the state", len(accepted))
	}
	want := []model.SkippableSegment{{StartSec: 0, EndSec: 45, Kind: model.SkippableRecap}}
	if got := accepted[0].entries["alpha-s01e01"]; !slices.Equal(got, want) {
		t.Errorf("accepted segments %v, want %v: the annotations stay in place", got, want)
	}
	if got := h.digests(); len(got) != 0 {
		t.Fatalf("digests %v recorded, want none: the state write failed", got)
	}

	unit, examined, err = h.tick(t)
	if err == nil {
		t.Fatal("second tick returned no error although the state still cannot be written")
	}
	if !examined || unit.ShowKey != "alpha" || unit.Season != 1 {
		t.Errorf("second tick examined %q season %d (examined=%v), want the same unit retried",
			unit.ShowKey, unit.Season, examined)
	}
	if got := len(h.bindings.bound()); got != 2 {
		t.Errorf("two ticks bound %d skippers, want 2: the same unit is retried", got)
	}
}

// TestRuntime_NoScanOrWrite proves (runtime.tick.6), E6: the runtime scans,
// renders and writes nothing itself; those belong to the three tools.
func TestRuntime_NoScanOrWrite(t *testing.T) {
	items := seasonEpisodes("Alpha", 1, 2)
	h := newRuntimeHarness(t, harnessConfig{items: items, script: noTools})

	if _, examined, err := h.tick(t); err == nil || !examined {
		t.Fatalf("tick = (examined=%v, err=%v), want the unit examined with the run's error", examined, err)
	}
	if h.series.scans != 0 {
		t.Errorf("the runtime scanned %d times, want 0", h.series.scans)
	}
	if got := len(h.series.renderCalls); got != 0 {
		t.Errorf("the runtime rendered %d times, want 0", got)
	}
	if got := h.writer.calls(); got != 0 {
		t.Errorf("the writer was called %d times, want 0", got)
	}
	if want := []string{"alpha-s01e01", "alpha-s01e02"}; !slices.Equal(h.series.ensured, want) {
		t.Errorf("fingerprints ensured for %v, want %v: the runtime's own work", h.series.ensured, want)
	}
}

// TestRuntime_Timeout proves (runtime.tick.3): a run blocking past the timeout
// is cancelled, the tick returns an error and no digest is recorded.
func TestRuntime_Timeout(t *testing.T) {
	timeout := 50 * time.Millisecond
	cancelled := make(chan struct{}, 1)
	h := newRuntimeHarness(t, harnessConfig{
		items: seasonEpisodes("Alpha", 1, 2),
		script: func(ctx context.Context, _ runToolSet, _ *bindRecorder) error {
			<-ctx.Done()
			cancelled <- struct{}{}
			return ctx.Err()
		},
		options: []RuntimeOption{WithTimeout(timeout)},
	})

	started := time.Now()
	unit, examined, err := h.tick(t)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("tick error = %v, want one wrapping %v", err, context.DeadlineExceeded)
	}
	if !examined || unit.ShowKey != "alpha" {
		t.Errorf("tick examined %q (examined=%v), want alpha", unit.ShowKey, examined)
	}
	if got := h.digests(); len(got) != 0 {
		t.Errorf("digests %v recorded, want none: the run did not return nil", got)
	}
	select {
	case <-cancelled:
	default:
		t.Error("the run never saw its context cancelled by the timeout")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("the tick took %v, want it bounded by the %v timeout", elapsed, timeout)
	}
}

// eventLog is the ordered record the run loop test builds from the runtime's
// reads and the scripted run.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(event string) {
	l.mu.Lock()
	l.events = append(l.events, event)
	l.mu.Unlock()
}

// count is how many times event was recorded.
func (l *eventLog) count(event string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, got := range l.events {
		if got == event {
			n++
		}
	}
	return n
}

func (l *eventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.events...)
}

// TestRuntime_RunLoopTicksUntilCancel proves (runtime.run.1): ticks run one
// after another with no overlap and Run returns when ctx is cancelled.
func TestRuntime_RunLoopTicksUntilCancel(t *testing.T) {
	log := &eventLog{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newRuntimeHarness(t, harnessConfig{
		items: seasonEpisodes("Alpha", 1, 2),
		// The run accepts no write, so the unit stays eligible and the loop has
		// something to examine on every tick.
		script: func(context.Context, runToolSet, *bindRecorder) error {
			log.add("run-start")
			runs := log.count("run-start")
			log.add("run-end")
			if runs >= 3 {
				cancel()
			}
			return nil
		},
		options: []RuntimeOption{WithInterval(10 * time.Millisecond), WithStartupDelay(0)},
	})
	h.lister.onRead = func() { log.add("tick") }

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.rt.Run(ctx)
	}()
	testboil.CheckTrueWithinTimeout(t, func(*testing.T) bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}, 5*time.Second, 2*time.Millisecond)

	want := []string{
		"tick", "run-start", "run-end",
		"tick", "run-start", "run-end",
		"tick", "run-start", "run-end",
	}
	if got := log.snapshot(); !slices.Equal(got, want) {
		t.Errorf("run loop events %v, want %v: three ticks, one after another, no overlap", got, want)
	}
}

// TestRuntime_ProgressLogs proves a tick reports its progress: the chosen scan
// unit, each fingerprint, the model run and the recorded digest, and an idle
// tick says that no unit is eligible.
func TestRuntime_ProgressLogs(t *testing.T) {
	h := newRuntimeHarness(t, harnessConfig{
		items:  seasonEpisodes("Alpha", 1, 2),
		script: writeBoundSet,
	})
	out := captureStdout(t, func() {
		if _, _, err := h.tick(t); err != nil {
			t.Errorf("tick: %v", err)
		}
	})
	for _, want := range []string{
		`scanning "Alpha" season 1 (2 episodes)`,
		`fingerprinting "Alpha S01E01.mkv" (1/2)`,
		`fingerprinted "Alpha S01E01.mkv" (1/2)`,
		`fingerprinting "Alpha S01E02.mkv" (2/2)`,
		`fingerprinted "Alpha S01E02.mkv" (2/2)`,
		`model run for "Alpha" season 1`,
		`"Alpha" season 1: run done, digest recorded`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tick log %q does not contain %q", out, want)
		}
	}
	if out = captureStdout(t, func() {
		if _, examined, err := h.tick(t); err != nil || examined {
			t.Errorf("second tick examined=%v err=%v, want no eligible unit", examined, err)
		}
	}); !strings.Contains(out, "no eligible scan unit") {
		t.Errorf("idle tick log %q does not say no unit is eligible", out)
	}
}

// TestRuntime_StateFileFormat proves (runtime.statefile.1): the state file
// carries the cursor unit key and the unit key to digest map, written through a
// temporary file and a rename so no temp file is left behind.
func TestRuntime_StateFileFormat(t *testing.T) {
	h := newRuntimeHarness(t, harnessConfig{
		items:  seasonEpisodes("Alpha", 1, 2),
		script: writeBoundSet,
	})
	unit, _, err := h.tick(t)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}

	raw, err := os.ReadFile(h.statePath)
	if err != nil {
		t.Fatalf("read state file: %v", err)
	}
	var got struct {
		Cursor  string            `json:"cursor"`
		Digests map[string]string `json:"digests"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("the state file is not the state JSON: %v\n%s", err, raw)
	}
	const wantKey = "alpha#1"
	if got.Cursor != wantKey {
		t.Errorf("cursor = %q, want %q", got.Cursor, wantKey)
	}
	wantDigest := series.Digest(unit, h.params, testSkipperVersion)
	if got.Digests[wantKey] != wantDigest {
		t.Errorf("digests[%q] = %q, want %q", wantKey, got.Digests[wantKey], wantDigest)
	}
	entries, err := os.ReadDir(filepath.Dir(h.statePath))
	if err != nil {
		t.Fatalf("read state dir: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != filepath.Base(h.statePath) {
			t.Errorf("state dir holds %q: a temp file was left behind", entry.Name())
		}
	}

	t.Run("a corrupt state file is an empty state", func(t *testing.T) {
		if err := os.WriteFile(h.statePath, []byte("{not json"), 0o644); err != nil {
			t.Fatalf("corrupt the state file: %v", err)
		}
		empty := readState(h.statePath)
		if empty.Cursor != "" || len(empty.Digests) != 0 {
			t.Errorf("readState of a corrupt file = %+v, want an empty state", empty)
		}
		unit, examined, err := h.tick(t)
		if err != nil {
			t.Fatalf("tick over a corrupt state file: %v", err)
		}
		if !examined || unit.ShowKey != "alpha" {
			t.Errorf("tick over a corrupt state examined %q (examined=%v), want alpha again",
				unit.ShowKey, examined)
		}
	})

	t.Run("a missing state file is an empty state", func(t *testing.T) {
		missing := readState(filepath.Join(t.TempDir(), "never", "state.json"))
		if missing.Cursor != "" || len(missing.Digests) != 0 {
			t.Errorf("readState of a missing file = %+v, want an empty state", missing)
		}
	})

	t.Run("a state file without digests is an empty digest map", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(path, []byte(`{"cursor":"alpha#1"}`), 0o644); err != nil {
			t.Fatalf("write state file: %v", err)
		}
		got := readState(path)
		if got.Digests == nil || len(got.Digests) != 0 {
			t.Errorf("readState of a digests-less file = %+v, want an empty, non-nil digest map", got)
		}
		if got.Cursor != "alpha#1" {
			t.Errorf("cursor = %q, want alpha#1", got.Cursor)
		}
	})

	t.Run("a state path under a regular file cannot be persisted", func(t *testing.T) {
		notADir := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
			t.Fatalf("write the blocking file: %v", err)
		}
		err := writeState(filepath.Join(notADir, "state.json"), state{Digests: map[string]string{}})
		if err == nil {
			t.Error("writeState under a regular file returned no error")
		}
	})
}

// TestNewRuntime_Validation proves (newruntime.1) and each With... refusal: a
// runtime without one of its seams or with a zero duration or version does not
// exist.
func TestNewRuntime_Validation(t *testing.T) {
	valid := func() []RuntimeOption {
		return []RuntimeOption{
			WithInterval(time.Hour),
			WithTimeout(10 * time.Minute),
			WithStartupDelay(time.Minute),
			WithStatePath(filepath.Join(t.TempDir(), "skipper", "state.json")),
			WithItems(&snapshotLister{}),
			WithGroup(series.NewGroup()),
			WithFingerprinter(&fakeSeries{}),
			WithSkipperFactory(&bindRecorder{}),
			WithSkipperVersion(testSkipperVersion),
		}
	}
	cases := []struct {
		name string
		put  func(opts []RuntimeOption) []RuntimeOption
		want string
	}{
		{
			name: "empty state path",
			put:  func(o []RuntimeOption) []RuntimeOption { o[3] = WithStatePath("  "); return o },
			want: "state path",
		},
		{
			name: "nil item lister",
			put:  func(o []RuntimeOption) []RuntimeOption { o[4] = WithItems(nil); return o },
			want: "item lister",
		},
		{
			name: "nil group",
			put:  func(o []RuntimeOption) []RuntimeOption { o[5] = WithGroup(nil); return o },
			want: "series group",
		},
		{
			name: "nil fingerprinter",
			put:  func(o []RuntimeOption) []RuntimeOption { o[6] = WithFingerprinter(nil); return o },
			want: "fingerprinter",
		},
		{
			name: "nil skipper factory",
			put:  func(o []RuntimeOption) []RuntimeOption { o[7] = WithSkipperFactory(nil); return o },
			want: "skipper factory",
		},
		{
			name: "zero interval",
			put:  func(o []RuntimeOption) []RuntimeOption { o[0] = WithInterval(0); return o },
			want: "interval",
		},
		{
			name: "zero timeout",
			put:  func(o []RuntimeOption) []RuntimeOption { o[1] = WithTimeout(0); return o },
			want: "timeout",
		},
		{
			name: "zero skipper version",
			put:  func(o []RuntimeOption) []RuntimeOption { o[8] = WithSkipperVersion(0); return o },
			want: "skipper version",
		},
	}
	if _, err := New(valid()...); err != nil {
		t.Fatalf("New with every option: %v", err)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, err := New(tc.put(valid())...)
			if err == nil {
				t.Fatalf("New accepted %s", tc.name)
			}
			if rt != nil {
				t.Errorf("New returned a runtime beside the error: %v", rt)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("New error %q does not name %q", err, tc.want)
			}
		})
	}
	t.Run("params default to the README defaults", func(t *testing.T) {
		r := &runtime{params: series.DefaultParams()}
		for _, opt := range valid() {
			opt(r)
		}
		if r.params != series.DefaultParams() {
			t.Errorf("a runtime without WithParams uses %+v, want series.DefaultParams()", r.params)
		}
	})
}

// TestRuntime_StartupDelayAndParams proves (runtime.withstartupdelay.1) and
// (runtime.withparams.1): Run holds its first tick for the startup delay, and
// the digest follows the configured params rather than hard-coded defaults.
func TestRuntime_StartupDelayAndParams(t *testing.T) {
	items := seasonEpisodes("Alpha", 1, 2)

	t.Run("no tick before the startup delay", func(t *testing.T) {
		delay := 200 * time.Millisecond
		h := newRuntimeHarness(t, harnessConfig{
			items:   items,
			script:  writeBoundSet,
			options: []RuntimeOption{WithStartupDelay(delay)},
		})
		ctx, cancel := context.WithCancel(context.Background())
		firstRead := make(chan time.Time, 1)
		h.lister.onRead = func() {
			select {
			case firstRead <- time.Now():
			default:
			}
		}
		started := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.rt.Run(ctx)
		}()
		testboil.CheckTrueWithinTimeout(t, func(*testing.T) bool {
			select {
			case readAt := <-firstRead:
				if waited := readAt.Sub(started); waited < delay {
					t.Errorf("the first tick ran %v after start, want the %v startup delay honoured", waited, delay)
				}
				return true
			default:
				return false
			}
		}, 5*time.Second, 5*time.Millisecond)
		cancel()
		testboil.CheckTrueWithinTimeout(t, func(*testing.T) bool {
			select {
			case <-done:
				return true
			default:
				return false
			}
		}, 5*time.Second, 2*time.Millisecond)
		if got := h.lister.readCount(); got != 1 {
			t.Errorf("the loop ticked %d times, want 1: the interval is an hour", got)
		}
	})

	t.Run("the digest follows the configured params", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "skipper", "state.json")
		withDefaults := newRuntimeHarness(t, harnessConfig{
			items:     items,
			script:    writeBoundSet,
			statePath: statePath,
		})
		unit, _, err := withDefaults.tick(t)
		if err != nil {
			t.Fatalf("tick with the default params: %v", err)
		}
		defaultDigest := series.Digest(unit, series.DefaultParams(), testSkipperVersion)
		if got := withDefaults.digests()["alpha#1"]; got != defaultDigest {
			t.Fatalf("digest with the default params = %q, want %q", got, defaultDigest)
		}

		changed := series.DefaultParams()
		changed.MinVotes = series.DefaultParams().MinVotes + 2
		withChanged := newRuntimeHarness(t, harnessConfig{
			items:     items,
			script:    writeBoundSet,
			params:    &changed,
			statePath: statePath,
		})
		unit, examined, err := withChanged.tick(t)
		if err != nil {
			t.Fatalf("tick with the changed params: %v", err)
		}
		if !examined {
			t.Fatal("the changed params examined no unit, want the unit re-run: its digest moved")
		}
		changedDigest := series.Digest(unit, changed, testSkipperVersion)
		if changedDigest == defaultDigest {
			t.Fatal("the digests with and without the changed params are equal, want them different")
		}
		if got := withChanged.digests()["alpha#1"]; got != changedDigest {
			t.Errorf("digest with the changed params = %q, want %q", got, changedDigest)
		}
		if got := len(withChanged.runner.recorded()); got != 1 {
			t.Errorf("the changed-params runtime ran the skipper %d times, want 1", got)
		}
	})
}
