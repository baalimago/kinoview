package skipper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// skipperImplementation is one implementation of the skipper contract. Every
// contract test runs against each implementation, including fakes.
type skipperImplementation struct {
	name string
	new  func(t *testing.T, wiring contractWiring) agents.SkipperFactory
}

func skipperImplementations() []skipperImplementation {
	return []skipperImplementation{
		{name: "NewFactory", new: newScriptedFactory},
	}
}

// contractWiring is everything a contract test injects into a factory: the
// scripted run, the fakes behind the three tools and the config dir no agent
// may touch.
type contractWiring struct {
	run       *scriptedRunner
	series    *fakeSeries
	writer    *fakeWriter
	configDir string
}

// newScriptedFactory builds the real factory over the contract's values: the
// scripted run replaces the model, so the config dir must stay untouched.
func newScriptedFactory(t *testing.T, wiring contractWiring) agents.SkipperFactory {
	t.Helper()
	f, err := NewFactory(
		WithModel("scripted-model"),
		WithConfigDir(wiring.configDir),
		WithSeries(wiring.series, wiring.series, wiring.series),
		WithWriter(wiring.writer),
		WithRunner(wiring.run),
	)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	return f
}

// fakeSeries answers the three series seams of the contract: it records every
// call and nominates one candidate per scan.
type fakeSeries struct {
	mu          sync.Mutex
	ensured     []string
	scans       int
	renderCalls [][]series.FrameRequest
}

// Ensure answers one fingerprint per episode, so every episode of a unit
// fingerprints.
func (s *fakeSeries) Ensure(_ context.Context, ep series.Episode) (series.Fingerprint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensured = append(s.ensured, ep.ID)
	return series.Fingerprint{ItemID: ep.ID}, nil
}

// Scan nominates one candidate covering the first two episodes.
func (s *fakeSeries) Scan(fingerprints []series.Fingerprint) []series.Candidate {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scans++
	if len(fingerprints) < 2 {
		return nil
	}
	return []series.Candidate{{
		Support: len(fingerprints),
		Score:   0.97,
		Segments: []series.CandidateSegment{
			{ItemID: fingerprints[0].ItemID, StartSec: 12, EndSec: 74},
			{ItemID: fingerprints[1].ItemID, StartSec: 14, EndSec: 76},
		},
	}}
}

// Render answers one still per request, in request order.
func (s *fakeSeries) Render(_ context.Context, requests []series.FrameRequest) ([]series.Still, error) {
	s.mu.Lock()
	s.renderCalls = append(s.renderCalls, requests)
	s.mu.Unlock()
	stills := make([]series.Still, 0, len(requests))
	for _, request := range requests {
		stills = append(stills, series.Still{
			ItemID: request.ItemID,
			AtSec:  request.AtSec,
			JPEG:   []byte{0xff, 0xd8, 0xff, 0xd9},
		})
	}
	return stills, nil
}

// fakeWriter records every write the skipper's write tool makes and refuses
// them all when failure is set.
type fakeWriter struct {
	failure error

	mu      sync.Mutex
	writes  []recordedWrite
	refused int
}

// recordedWrite is one accepted write: the episode ids of the unit and the
// entries the tool passed.
type recordedWrite struct {
	ids     []string
	entries map[string][]model.SkippableSegment
}

// SetSkippable records the write and answers the configured failure when set.
func (w *fakeWriter) SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failure != nil {
		w.refused++
		return w.failure
	}
	w.writes = append(w.writes, recordedWrite{
		ids:     append([]string(nil), ids...),
		entries: entries,
	})
	return nil
}

// accepted returns the writes the writer accepted.
func (w *fakeWriter) accepted() []recordedWrite {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]recordedWrite(nil), w.writes...)
}

// calls returns how many write calls reached the writer, accepted or refused.
func (w *fakeWriter) calls() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.writes) + w.refused
}

// scriptedRunner stands in for the model: it records what every run was
// offered and then runs the script over that run's tools.
type scriptedRunner struct {
	script func(ctx context.Context, set runToolSet) error

	mu   sync.Mutex
	runs []recordedRun
}

// recordedRun is what one scripted run was offered.
type recordedRun struct {
	prompt string
	names  []string
}

// Run records the run and runs its script.
func (r *scriptedRunner) Run(ctx context.Context, prompt string, runTools []models.LLMTool) error {
	set := newRunToolSet(runTools)
	r.mu.Lock()
	r.runs = append(r.runs, recordedRun{prompt: prompt, names: set.names})
	r.mu.Unlock()
	return r.script(ctx, set)
}

// recorded returns what every scripted run was offered.
func (r *scriptedRunner) recorded() []recordedRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedRun(nil), r.runs...)
}

// runToolSet is the tool set of one run, by name.
type runToolSet struct {
	names  []string
	byName map[string]models.LLMTool
}

// newRunToolSet indexes one run's tools by the name the model sees.
func newRunToolSet(runTools []models.LLMTool) runToolSet {
	set := runToolSet{
		names:  make([]string, 0, len(runTools)),
		byName: make(map[string]models.LLMTool, len(runTools)),
	}
	for _, tool := range runTools {
		name := tool.Specification().Name
		set.names = append(set.names, name)
		set.byName[name] = tool
	}
	return set
}

// call runs one tool of the run by name, as the model would.
func (s runToolSet) call(name string, input models.Input) (string, error) {
	tool, ok := s.byName[name]
	if !ok {
		return "", fmt.Errorf("the run offers no tool named %q", name)
	}
	return tool.Call(input)
}

// skipperUnit is a scan unit of one season holding the given episode ids.
func skipperUnit(ids ...string) series.ScanUnit {
	unit := series.ScanUnit{ShowKey: "stargate", ShowName: "Stargate", Season: 2}
	for index, id := range ids {
		unit.Episodes = append(unit.Episodes, series.Episode{
			ID:      id,
			Name:    id + ".mkv",
			Path:    "/media/" + id + ".mkv",
			Size:    int64(1000 + index),
			ModTime: time.Unix(1700000000, 0).UTC(),
			Season:  unit.Season,
			Episode: index + 1,
		})
	}
	return unit
}

// renderInput asks for one still of one episode.
func renderInput(itemID string, atSec float64) models.Input {
	return models.Input{"frames": []any{
		map[string]any{"itemId": itemID, "atSec": atSec},
	}}
}

// annotationSet is one valid write of one recap segment of one episode.
func annotationSet(itemID string) models.Input {
	return models.Input{"episodes": []any{
		map[string]any{
			"itemId": itemID,
			"segments": []any{
				map[string]any{"startSec": 0.0, "endSec": 45.0, "kind": string(model.SkippableRecap)},
			},
		},
	}}
}

// contractRun is one bound skipper of the contract suite: the unit it is bound
// to, the fakes behind its tools and the recorded run.
type contractRun struct {
	unit      series.ScanUnit
	skipper   agents.Skipper
	series    *fakeSeries
	writer    *fakeWriter
	runner    *scriptedRunner
	configDir string
}

// newContractRun binds one skipper of impl to a three-episode unit, behind a
// scripted run.
func newContractRun(t *testing.T, impl skipperImplementation, script func(t *testing.T, set runToolSet) error) contractRun {
	t.Helper()
	wiring := contractWiring{
		run: &scriptedRunner{script: func(ctx context.Context, set runToolSet) error {
			return script(t, set)
		}},
		series:    &fakeSeries{},
		writer:    &fakeWriter{},
		configDir: filepath.Join(t.TempDir(), "clai"),
	}
	unit := skipperUnit("ep-1", "ep-2", "ep-3")
	bound, err := impl.new(t, wiring).Bind(unit)
	if err != nil {
		t.Fatalf("%s Bind: %v", impl.name, err)
	}
	return contractRun{
		unit:      unit,
		skipper:   bound,
		series:    wiring.series,
		writer:    wiring.writer,
		runner:    wiring.run,
		configDir: wiring.configDir,
	}
}

// TestSkipperContract_WriteAccepted proves (skipper.analyzeseries.1), E2, E4, R3:
// a run calling find, render then a valid write returns nil after exactly one
// accepted write of the whole scan-unit set.
func TestSkipperContract_WriteAccepted(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(findToolName, nil); err != nil {
					return err
				}
				if _, err := set.call(renderToolName, renderInput("ep-1", 12)); err != nil {
					return err
				}
				_, err := set.call(writeToolName, annotationSet("ep-1"))
				return err
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err != nil {
				t.Fatalf("AnalyzeSeries: %v", err)
			}
			writes := run.writer.accepted()
			if len(writes) != 1 {
				t.Fatalf("writer accepted %d sets, want exactly 1", len(writes))
			}
			if want := []string{"ep-1", "ep-2", "ep-3"}; !slices.Equal(writes[0].ids, want) {
				t.Errorf("write covered ids %v, want %v", writes[0].ids, want)
			}
			segments := writes[0].entries["ep-1"]
			want := []model.SkippableSegment{{StartSec: 0, EndSec: 45, Kind: model.SkippableRecap}}
			if !slices.Equal(segments, want) {
				t.Errorf("write set ep-1 to %v, want %v", segments, want)
			}
		})
	}
}

// TestSkipperContract_NoWrite proves (skipper.analyzeseries.1), E4: a run that
// ends without an accepted write returns an error naming the missing write and
// never reaches the writer.
func TestSkipperContract_NoWrite(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(findToolName, nil); err != nil {
					return err
				}
				_, err := set.call(renderToolName, renderInput("ep-1", 12))
				return err
			})
			err := run.skipper.AnalyzeSeries(context.Background())
			if err == nil {
				t.Fatal("AnalyzeSeries returned nil for a run that wrote nothing")
			}
			if !strings.Contains(err.Error(), writeToolName) {
				t.Errorf("error %q does not name the missing %s write", err, writeToolName)
			}
			if calls := run.writer.calls(); calls != 0 {
				t.Errorf("writer got %d calls, want 0", calls)
			}
		})
	}
}

// TestSkipperContract_OneRunOneToolSet proves (skipper.analyzeseries.2), R2, R7:
// one model run per call, offering exactly the three series tools and no other.
func TestSkipperContract_OneRunOneToolSet(t *testing.T) {
	allowed := []string{findToolName, renderToolName, writeToolName}
	for _, impl := range skipperImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(findToolName, nil); err != nil {
					return err
				}
				_, err := set.call(writeToolName, annotationSet("ep-2"))
				return err
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err != nil {
				t.Fatalf("AnalyzeSeries: %v", err)
			}
			runs := run.runner.recorded()
			if len(runs) != 1 {
				t.Fatalf("model ran %d times, want exactly 1", len(runs))
			}
			names := slices.Clone(runs[0].names)
			slices.Sort(names)
			want := slices.Clone(allowed)
			slices.Sort(want)
			if !slices.Equal(names, want) {
				t.Errorf("the run offered tools %v, want exactly %v", names, want)
			}
		})
	}
}

// TestSkipperContract_ToolsBoundToUnit proves (skipper.analyzeseries.4), E1: a
// tool called with an item id outside the bound unit refuses it and the write
// never reaches the writer.
func TestSkipperContract_ToolsBoundToUnit(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name+"/write", func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(findToolName, nil); err != nil {
					return err
				}
				_, err := set.call(writeToolName, annotationSet("ep-outside"))
				if err == nil {
					t.Error("the write tool accepted an item id outside the bound unit")
				}
				return nil
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err == nil {
				t.Fatal("AnalyzeSeries returned nil although no write was accepted")
			}
			if calls := run.writer.calls(); calls != 0 {
				t.Errorf("writer got %d calls for an id outside the unit, want 0", calls)
			}
		})
		t.Run(impl.name+"/render", func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				_, err := set.call(renderToolName, renderInput("ep-outside", 12))
				if err == nil {
					t.Error("the render tool accepted an item id outside the bound unit")
				}
				return nil
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err == nil {
				t.Fatal("AnalyzeSeries returned nil although no write was accepted")
			}
			if len(run.series.renderCalls) != 0 {
				t.Errorf("renderer got %d calls for an id outside the unit, want 0", len(run.series.renderCalls))
			}
		})
	}
}

// TestSkipperContract_RunFailure proves (skipper.analyzeseries.3), E4, R3: a
// model, tool or context failure returns an error and leaves every annotation
// untouched, including a run that wrote a valid set and then failed.
func TestSkipperContract_RunFailure(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name+"/runner error", func(t *testing.T) {
			wantErr := errors.New("model exploded")
			run := newContractRun(t, impl, func(*testing.T, runToolSet) error {
				return wantErr
			})
			err := run.skipper.AnalyzeSeries(context.Background())
			if !errors.Is(err, wantErr) {
				t.Fatalf("AnalyzeSeries error %v, want it to wrap %v", err, wantErr)
			}
			if writes := run.writer.accepted(); len(writes) != 0 {
				t.Errorf("writer accepted %d sets, want 0", len(writes))
			}
		})
		t.Run(impl.name+"/refused write", func(t *testing.T) {
			refusal := errors.New("storage refused the set")
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(writeToolName, annotationSet("ep-1")); err != nil {
					t.Errorf("the write tool refused a valid set: %v", err)
				}
				return nil
			})
			run.writer.failure = refusal
			err := run.skipper.AnalyzeSeries(context.Background())
			if !errors.Is(err, refusal) {
				t.Fatalf("AnalyzeSeries error %v, want it to wrap the writer's %v", err, refusal)
			}
			if writes := run.writer.accepted(); len(writes) != 0 {
				t.Errorf("writer accepted %d sets, want 0", len(writes))
			}
		})
		t.Run(impl.name+"/cancelled context", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			run := newContractRun(t, impl, func(_ *testing.T, set runToolSet) error {
				return ctx.Err()
			})
			if err := run.skipper.AnalyzeSeries(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("AnalyzeSeries error %v, want %v", err, context.Canceled)
			}
			if writes := run.writer.accepted(); len(writes) != 0 {
				t.Errorf("writer accepted %d sets, want 0", len(writes))
			}
		})
		t.Run(impl.name+"/write then runner error", func(t *testing.T) {
			wantErr := errors.New("the next model turn exploded")
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(writeToolName, annotationSet("ep-1")); err != nil {
					return err
				}
				return wantErr
			})
			err := run.skipper.AnalyzeSeries(context.Background())
			if !errors.Is(err, wantErr) {
				t.Fatalf("AnalyzeSeries error %v, want it to wrap %v", err, wantErr)
			}
			if calls := run.writer.calls(); calls != 0 {
				t.Errorf("writer got %d calls after a write then a failed run, want 0", calls)
			}
			if writes := run.writer.accepted(); len(writes) != 0 {
				t.Errorf("writer accepted %d sets, want 0", len(writes))
			}
		})
		t.Run(impl.name+"/write then cancelled context", func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				if _, err := set.call(writeToolName, annotationSet("ep-1")); err != nil {
					return err
				}
				cancel()
				return ctx.Err()
			})
			if err := run.skipper.AnalyzeSeries(ctx); !errors.Is(err, context.Canceled) {
				t.Fatalf("AnalyzeSeries error %v, want %v", err, context.Canceled)
			}
			if calls := run.writer.calls(); calls != 0 {
				t.Errorf("writer got %d calls after a write then a cancelled run, want 0", calls)
			}
			if writes := run.writer.accepted(); len(writes) != 0 {
				t.Errorf("writer accepted %d sets, want 0", len(writes))
			}
		})
	}
}

// TestSkipperContract_Prompt proves (skipper.analyzeseries.5), R6, E2: the prompt
// names the three tools and the six kinds, states that a candidate proves
// repetition and not skippability, that the frames are looked at before a kind
// is written, and that a write replaces the whole scan-unit set.
func TestSkipperContract_Prompt(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				_, err := set.call(writeToolName, annotationSet("ep-1"))
				return err
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err != nil {
				t.Fatalf("AnalyzeSeries: %v", err)
			}
			runs := run.runner.recorded()
			if len(runs) != 1 {
				t.Fatalf("model ran %d times, want exactly 1", len(runs))
			}
			prompt := runs[0].prompt
			for _, want := range []string{
				findToolName, renderToolName, writeToolName,
				string(model.SkippableRecap), string(model.SkippableIntro),
				string(model.SkippableCredits), string(model.SkippablePreview),
				string(model.SkippableBumper), string(model.SkippableOther),
				"signal repetition", "not skippability",
				"stills", "replaces the whole scan-unit set",
			} {
				if !strings.Contains(prompt, want) {
					t.Errorf("prompt does not contain %q", want)
				}
			}
			if strings.Contains(strings.ToLower(prompt), "trust") {
				t.Errorf("prompt tells the model to trust the scanner's score: %q", prompt)
			}
		})
	}
}

// TestSkipperContract_FakeRunnerNoModel proves (withrunner.1), R2: a factory
// built with a runner constructs no clai agent and makes no model call.
func TestSkipperContract_FakeRunnerNoModel(t *testing.T) {
	for _, impl := range skipperImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			run := newContractRun(t, impl, func(t *testing.T, set runToolSet) error {
				_, err := set.call(writeToolName, annotationSet("ep-1"))
				return err
			})
			if err := run.skipper.AnalyzeSeries(context.Background()); err != nil {
				t.Fatalf("AnalyzeSeries: %v", err)
			}
			if runs := run.runner.recorded(); len(runs) != 1 {
				t.Fatalf("scripted runner ran %d times, want exactly 1", len(runs))
			}
			// The factory's config dir is created by a clai agent's Setup, so an
			// untouched path proves no clai agent was constructed.
			if _, err := os.Stat(run.configDir); !os.IsNotExist(err) {
				t.Errorf("a clai agent was constructed: config dir %q exists (stat err %v)", run.configDir, err)
			}
		})
	}
}
