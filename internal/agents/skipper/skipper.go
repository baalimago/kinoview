// Package skipper is the opt-in vision-capable agent that verifies one scan
// unit's repeat candidates: it sees the scanner's candidates, looks at rendered
// frames, and writes one validated annotation set. (R6, R7)
package skipper

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/baalimago/clai/pkg/agent"
	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/agents/tools"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// minEpisodes is the README skipper parameter Min episodes: a repeat needs at
// least two episodes to repeat across. (skipperfactory.bind.1, E6)
const minEpisodes = 2

// tokenStoploss is the request-footprint token cap of the production runner's
// agent, the only limit on a run: tool calls are unlimited, and crossing the
// cap injects clai's handover instructions. (runner.run.1)
const tokenStoploss = 400_000

// Runner performs one model run over the tools it is given. The production
// runner is a clai agent with the model, the config dir and a token stoploss.
type Runner interface {
	// Run runs the model once with prompt and tools until it answers or its
	// token stoploss fires.
	//  (runner.run.1) Only the given tools are offered to the model, and the run
	//  returns nil when the model answers. (R7, R2)
	Run(ctx context.Context, prompt string, tools []models.LLMTool) error
}

// factory is the SkipperFactory implementation; NewFactory fills it from the
// options, and its fields belong to the package.
type factory struct {
	model     string
	configDir string
	fp        series.Fingerprinter
	sc        series.Scanner
	fr        series.FrameRenderer
	writer    agents.SkippableWriter
	runner    Runner
}

// FactoryOption configures NewFactory.
type FactoryOption func(*factory)

// WithModel sets the vision-capable model.
//
//	(withmodel.1) The model is used for every run; an empty model is refused by
//	NewFactory, so no skipper exists without one. (E5)
func WithModel(model string) FactoryOption {
	return func(f *factory) {
		f.model = model
	}
}

// WithConfigDir sets the clai config directory the run's agent reads.
//
//	(withconfigdir.1) An empty directory is refused by NewFactory. (R2)
func WithConfigDir(dir string) FactoryOption {
	return func(f *factory) {
		f.configDir = dir
	}
}

// WithSeries sets the fingerprinter, scanner and renderer the three tools use.
//
//	(withseries.1) The three tools of a bound skipper use exactly these values,
//	and a nil one is refused by NewFactory. (E1, E6)
func WithSeries(fp series.Fingerprinter, sc series.Scanner, fr series.FrameRenderer) FactoryOption {
	return func(f *factory) {
		f.fp = fp
		f.sc = sc
		f.fr = fr
	}
}

// WithWriter sets the skippable writer the write tool uses.
//
//	(withwriter.1) Every accepted write goes through this writer and a nil one
//	is refused by NewFactory. (R3)
func WithWriter(w agents.SkippableWriter) FactoryOption {
	return func(f *factory) {
		f.writer = w
	}
}

// WithRunner replaces the model run.
//
//	(withrunner.1) With a runner set, no clai agent and no model call exists.
//	(R2)
func WithRunner(r Runner) FactoryOption {
	return func(f *factory) {
		f.runner = r
	}
}

// NewFactory returns the SkipperFactory.
//
//	(newfactory.1) An empty model, an empty config dir, or a nil fingerprinter,
//	scanner, renderer or writer is an error: without them no skipper exists.
//	(E5)
func NewFactory(opts ...FactoryOption) (agents.SkipperFactory, error) {
	f := factory{}
	for _, opt := range opts {
		opt(&f)
	}
	if err := f.validate(); err != nil {
		return nil, err
	}
	if f.runner == nil {
		f.runner = newClaiRunner(f.model, f.configDir)
	}
	return &f, nil
}

// validate refuses a factory that cannot run a skipper: without a model, a
// config dir, the three series values and the writer there is no skipper.
//
//	(newfactory.1)
func (f *factory) validate() error {
	if strings.TrimSpace(f.model) == "" {
		return fmt.Errorf("skipper: new factory: model must not be blank")
	}
	if strings.TrimSpace(f.configDir) == "" {
		return fmt.Errorf("skipper: new factory: config dir must not be blank")
	}
	if f.fp == nil {
		return fmt.Errorf("skipper: new factory: fingerprinter must not be nil")
	}
	if f.sc == nil {
		return fmt.Errorf("skipper: new factory: scanner must not be nil")
	}
	if f.fr == nil {
		return fmt.Errorf("skipper: new factory: frame renderer must not be nil")
	}
	if f.writer == nil {
		return fmt.Errorf("skipper: new factory: skippable writer must not be nil")
	}
	return nil
}

// Bind returns a skipper whose three tools are constructed over unit alone, so
// no tool of one bound skipper can reach another unit.
//
//	(skipperfactory.bind.1) (skipperfactory.bind.2) (E1)
func (f *factory) Bind(unit series.ScanUnit) (agents.Skipper, error) {
	if len(unit.Episodes) < minEpisodes {
		return nil, fmt.Errorf(
			"skipper: bind %q season %d: %d episodes, need at least %d",
			unit.ShowName, unit.Season, len(unit.Episodes), minEpisodes)
	}
	return &boundSkipper{
		unit:   unit,
		fp:     f.fp,
		sc:     f.sc,
		fr:     f.fr,
		writer: f.writer,
		runner: f.runner,
	}, nil
}

// boundSkipper is one skipper bound to one scan unit: it owns no state between
// runs, so bound skippers of different units share nothing.
type boundSkipper struct {
	unit   series.ScanUnit
	fp     series.Fingerprinter
	sc     series.Scanner
	fr     series.FrameRenderer
	writer agents.SkippableWriter
	runner Runner
}

// AnalyzeSeries runs one model run over the three series tools bound to the
// skipper's unit and succeeds only after the write tool accepted one complete
// annotation set and the injected writer stored it.
//
//	(skipper.analyzeseries.1) (skipper.analyzeseries.2) (skipper.analyzeseries.3)
//	(skipper.analyzeseries.4) (skipper.analyzeseries.5)
func (e *boundSkipper) AnalyzeSeries(ctx context.Context) error {
	stager := &writeStager{inner: e.writer}
	runTools, err := e.runTools(stager)
	if err != nil {
		return e.runError(err)
	}
	if err := e.runner.Run(ctx, skipperPrompt(e.unit), runTools); err != nil {
		return e.runError(err)
	}
	if err := stager.commit(); err != nil {
		return e.runError(err)
	}
	return nil
}

// runError names the unit and the season the failed run was for.
func (e *boundSkipper) runError(err error) error {
	return fmt.Errorf("skipper: analyze %q season %d: %w", e.unit.ShowName, e.unit.Season, err)
}

// runTools builds the three series tools of one run, bound to the skipper's
// unit and writing through stager. No other tool is ever offered.
//
//	(skipper.analyzeseries.2) (skipper.analyzeseries.4) (E1)
func (e *boundSkipper) runTools(stager agents.SkippableWriter) ([]models.LLMTool, error) {
	find, err := tools.NewSeriesFindRepeatsTool(e.unit, e.fp, e.sc)
	if err != nil {
		return nil, err
	}
	render, err := tools.NewSeriesRenderFramesTool(e.unit, e.fr)
	if err != nil {
		return nil, err
	}
	write, err := tools.NewSeriesWriteSkippableTool(e.unit, stager)
	if err != nil {
		return nil, err
	}
	return []models.LLMTool{find, render, write}, nil
}

// writeStager holds the injected skippable writer at arm's length for one run:
// the set the write tool accepted is staged and reaches the injected writer
// only when the run returns nil, so a model, tool or context failure after a
// write leaves every annotation untouched.
//
//	(skipper.analyzeseries.1) (skipper.analyzeseries.3)
type writeStager struct {
	inner agents.SkippableWriter

	mu     sync.Mutex
	staged *stagedWrite
}

// stagedWrite is the whole scan-unit set the run's write tool last accepted: a
// later accepted set replaces it, as a write replaces the whole set.
// (skipper.analyzeseries.1)
type stagedWrite struct {
	ids     []string
	entries map[string][]model.SkippableSegment
}

// SetSkippable stages the set the write tool accepted and answers nil: the
// injected writer is called by commit alone.
func (w *writeStager) SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error {
	w.mu.Lock()
	w.staged = &stagedWrite{ids: ids, entries: entries}
	w.mu.Unlock()
	return nil
}

// commit hands the staged set to the injected writer once the run returned nil:
// a run that staged no write is the missing-write error and stores nothing.
//
//	(skipper.analyzeseries.1) (skipper.analyzeseries.3)
func (w *writeStager) commit() error {
	w.mu.Lock()
	staged := w.staged
	w.mu.Unlock()
	if staged == nil {
		return fmt.Errorf("the run ended without an accepted %s write", writeToolName)
	}
	if err := w.inner.SetSkippable(staged.ids, staged.entries); err != nil {
		return fmt.Errorf("store the accepted %s write: %w", writeToolName, err)
	}
	return nil
}

// Tool names of the one run, in the order the prompt describes them.
// (skipper.analyzeseries.2)
const (
	findToolName   = "series_find_repeats"
	renderToolName = "series_render_frames"
	writeToolName  = "series_write_skippable"
)

// promptKinds is the closed six-kind set the prompt names, in the order the
// write tool's schema lists it. (skipper.analyzeseries.5)
var promptKinds = []model.SkippableKind{
	model.SkippableRecap,
	model.SkippableIntro,
	model.SkippableCredits,
	model.SkippablePreview,
	model.SkippableBumper,
	model.SkippableOther,
}

// skipperPrompt is the prompt of one skipper run: it names the three tools, the
// six kinds, and states that a candidate proves repetition and not
// skippability, that the frames must be looked at before a kind is written,
// and that a write replaces the whole scan-unit set.
//
//	(skipper.analyzeseries.5) (R6, E2)
func skipperPrompt(unit series.ScanUnit) string {
	kinds := make([]string, 0, len(promptKinds))
	for _, kind := range promptKinds {
		kinds = append(kinds, string(kind))
	}
	return fmt.Sprintf(`You are the skipper of one season of a series: %q, season %d, %d episodes.

Your tools, and nothing else:
- %s: fingerprint every episode of this season and return the repeated intervals the audio scan nominated.
- %s: render small stills of this season at the times you name, so you can see them.
- %s: replace the whole skippable annotation set of this season in one call.

What a candidate is: the scan proves that the same audio signal repeats in two or more episodes. A candidate proves signal repetition and not skippability. The scanner's score only ranks how strong that repetition is; it is no evidence that anyone would want to skip it.

How to decide:
1. Call %s and read its candidates.
2. For every candidate, call %s at the candidate's boundaries and look at the stills before you decide any kind. Do not assign a kind from the times alone.
3. Assign each kept interval one of the six kinds: %s.
4. Call %s once with the complete annotation set of this season: every episode you annotated, with all of its segments. A write replaces the whole scan-unit set, so an episode you leave out is cleared; list every episode that keeps a segment, and list all of an episode's segments together.
`, unit.ShowName, unit.Season, len(unit.Episodes),
		findToolName, renderToolName, writeToolName,
		findToolName, renderToolName, strings.Join(kinds, ", "), writeToolName)
}

// claiRunner is the production runner: one clai agent per run, with the model,
// the config dir and the token stoploss. (runner.run.1)
type claiRunner struct {
	model     string
	configDir string
	// newQuerier builds the model seam of one run. The production seam is
	// newClaiQuerier, a clai agent; a test substitutes a stub so the run offers
	// its tools without a model call.
	newQuerier func(ctx context.Context, cfg runConfig) (querier, error)
}

// runConfig is what one run offers the model: its model, its config dir, its
// prompt and exactly its tools. (runner.run.1)
type runConfig struct {
	model     string
	configDir string
	prompt    string
	tools     []models.LLMTool
}

// querier is the model seam: one chat in, one chat out. *agent.Agent
// satisfies it. (runner.run.1)
type querier interface {
	Query(ctx context.Context, chat models.Chat) (models.Chat, error)
}

// newClaiRunner returns the production runner: a clai agent with the model,
// the config dir and the token stoploss.
func newClaiRunner(model, configDir string) Runner {
	return &claiRunner{model: model, configDir: configDir, newQuerier: newClaiQuerier}
}

// Run offers only tools to the model and returns nil once it answers.
//
//	(runner.run.1) (R7, R2)
func (r *claiRunner) Run(ctx context.Context, prompt string, runTools []models.LLMTool) error {
	cfg := runConfig{model: r.model, configDir: r.configDir, prompt: prompt, tools: runTools}
	q, err := r.newQuerier(ctx, cfg)
	if err != nil {
		return fmt.Errorf("skipper: set up the model run: %w", err)
	}
	chat, err := q.Query(ctx, models.Chat{Messages: []models.Message{{Role: "user", Content: prompt}}})
	if err != nil {
		return fmt.Errorf("skipper: model run: %w", err)
	}
	if _, _, err := chat.LastOfRole("assistant"); err != nil {
		return fmt.Errorf("skipper: model run ended without an answer: %w", err)
	}
	return nil
}

// newClaiQuerier builds the production model seam: one clai agent with the
// model, the config dir, the prompt and only the run's tools.
//
//	(runner.run.1) (R2)
func newClaiQuerier(ctx context.Context, cfg runConfig) (querier, error) {
	a := agent.New(
		agent.WithModel(cfg.model),
		agent.WithConfigDir(cfg.configDir),
		agent.WithPrompt(cfg.prompt),
		agent.WithTools(cfg.tools),
		agent.WithStoploss(agent.Stoploss{MaxTokens: tokenStoploss}),
		agent.WithLogger(slog.New(progressLog{})),
		agent.WithSlogLevel(slog.LevelInfo),
	)
	if err := a.Setup(ctx); err != nil {
		return nil, err
	}
	return &a, nil
}

// progressLog is the slog.Handler of one skipper run: clai emits one record per
// completed model message, and progressLog renders each as one skipper
// progress line, so a running skipper is visible in the serve log.
type progressLog struct{}

// Enabled reports every record enabled: the caller picks the level through the
// agent's slog level, and the record is the progress line.
func (progressLog) Enabled(context.Context, slog.Level) bool { return true }

// Handle writes one progress line naming the message kind, the tool when there
// is one, and the compacted message text.
func (progressLog) Handle(_ context.Context, r slog.Record) error {
	kind, text, tool := "message", r.Message, ""
	r.Attrs(func(a slog.Attr) bool {
		switch a.Key {
		case "kind":
			kind = a.Value.String()
		case "text":
			text = a.Value.String()
		case "tool":
			tool = a.Value.String()
		}
		return true
	})
	text = strings.Join(strings.Fields(text), " ")
	if tool != "" {
		ancli.Noticef("skipper: model %s %s: %s", kind, tool, text)
		return nil
	}
	ancli.Noticef("skipper: model %s: %s", kind, text)
	return nil
}

// WithAttrs answers an equivalent handler: every progress line is rendered in
// full, so no attribute state is carried.
func (progressLog) WithAttrs([]slog.Attr) slog.Handler { return progressLog{} }

// WithGroup answers an equivalent handler: the progress lines are flat.
func (progressLog) WithGroup(string) slog.Handler { return progressLog{} }

var (
	_ agents.Skipper        = (*boundSkipper)(nil)
	_ agents.SkipperFactory = (*factory)(nil)
	_ Runner                = (*claiRunner)(nil)
)
