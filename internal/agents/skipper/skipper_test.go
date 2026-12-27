package skipper

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/series"
)

// skipperFactories is the factory wiring the unit tests share: the real series
// seam fakes and a real writer fake, behind the given runner.
type skipperFactories struct {
	series *fakeSeries
	writer *fakeWriter
}

// newUnitFactory builds a factory over the fakes and the given runner.
func newUnitFactory(t *testing.T, runner Runner, model, configDir string) (agents.SkipperFactory, skipperFactories) {
	t.Helper()
	fakes := skipperFactories{series: &fakeSeries{}, writer: &fakeWriter{}}
	f, err := NewFactory(
		WithModel(model),
		WithConfigDir(configDir),
		WithSeries(fakes.series, fakes.series, fakes.series),
		WithWriter(fakes.writer),
		WithRunner(runner),
	)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	return f, fakes
}

// TestSkipperFactory_BindFewEpisodes proves (skipperfactory.bind.1), E1, E6: a
// unit with fewer than two episodes cannot be bound, and the error names the
// episode count.
func TestSkipperFactory_BindFewEpisodes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		episodes []string
		want     string
	}{
		{name: "zero episodes", episodes: nil, want: "0 episodes"},
		{name: "one episode", episodes: []string{"ep-1"}, want: "1 episodes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newUnitFactory(t, &scriptedRunner{}, "scripted-model", t.TempDir())
			bound, err := f.Bind(skipperUnit(tc.episodes...))
			if err == nil {
				t.Fatal("Bind accepted a unit with fewer than two episodes")
			}
			if bound != nil {
				t.Errorf("Bind returned a skipper beside the error: %v", bound)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Bind error %q does not name the episode count %q", err, tc.want)
			}
		})
	}
}

// TestSkipperFactory_BindIndependent proves (skipperfactory.bind.2), E1: two
// binds through one factory return independent skippers whose tools refuse the
// other unit's ids.
func TestSkipperFactory_BindIndependent(t *testing.T) {
	runner := &scriptedRunner{}
	f, fakes := newUnitFactory(t, runner, "scripted-model", filepath.Join(t.TempDir(), "clai"))
	first, err := f.Bind(skipperUnit("a-1", "a-2"))
	if err != nil {
		t.Fatalf("Bind first unit: %v", err)
	}
	second, err := f.Bind(skipperUnit("b-1", "b-2"))
	if err != nil {
		t.Fatalf("Bind second unit: %v", err)
	}
	cases := []struct {
		name        string
		skipper     agents.Skipper
		itemID      string
		wantRefused bool
	}{
		{name: "first refuses the second unit's id", skipper: first, itemID: "b-1", wantRefused: true},
		{name: "first accepts its own id", skipper: first, itemID: "a-1", wantRefused: false},
		{name: "second refuses the first unit's id", skipper: second, itemID: "a-1", wantRefused: true},
		{name: "second accepts its own id", skipper: second, itemID: "b-1", wantRefused: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			refused := false
			runner.script = func(_ context.Context, set runToolSet) error {
				_, writeErr := set.call(writeToolName, annotationSet(tc.itemID))
				refused = writeErr != nil
				return nil
			}
			analyzeErr := tc.skipper.AnalyzeSeries(context.Background())
			if refused != tc.wantRefused {
				t.Errorf("write of %q refused = %v, want %v", tc.itemID, refused, tc.wantRefused)
			}
			if (analyzeErr != nil) != tc.wantRefused {
				t.Errorf("AnalyzeSeries error = %v, want an error: %v", analyzeErr, tc.wantRefused)
			}
		})
	}
	writes := fakes.writer.accepted()
	if len(writes) != 2 {
		t.Fatalf("writer accepted %d sets, want 2", len(writes))
	}
	if !slices.Equal(writes[0].ids, []string{"a-1", "a-2"}) {
		t.Errorf("the first skipper wrote ids %v, want [a-1 a-2]", writes[0].ids)
	}
	if !slices.Equal(writes[1].ids, []string{"b-1", "b-2"}) {
		t.Errorf("the second skipper wrote ids %v, want [b-1 b-2]", writes[1].ids)
	}
}

// TestNewFactory_Validation proves (newfactory.1), (withmodel.1),
// (withconfigdir.1), (withseries.1), (withwriter.1) and E5: every missing
// dependency is a constructor error, and a full factory hands the writer and
// the three series values to every skipper it binds.
func TestNewFactory_Validation(t *testing.T) {
	fake := &fakeSeries{}
	writer := &fakeWriter{}
	valid := []FactoryOption{
		WithModel("vision-model"),
		WithConfigDir("/tmp/clai"),
		WithSeries(fake, fake, fake),
		WithWriter(writer),
		WithRunner(&scriptedRunner{}),
	}
	cases := []struct {
		name    string
		options func() []FactoryOption
		want    string
	}{
		{
			name: "empty model",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[0] = WithModel("")
				return replaced
			},
			want: "model",
		},
		{
			name: "empty config dir",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[1] = WithConfigDir("")
				return replaced
			},
			want: "config dir",
		},
		{
			name: "nil fingerprinter",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[2] = WithSeries(nil, fake, fake)
				return replaced
			},
			want: "fingerprinter",
		},
		{
			name: "nil scanner",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[2] = WithSeries(fake, nil, fake)
				return replaced
			},
			want: "scanner",
		},
		{
			name: "nil frame renderer",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[2] = WithSeries(fake, fake, nil)
				return replaced
			},
			want: "frame renderer",
		},
		{
			name: "nil writer",
			options: func() []FactoryOption {
				replaced := slices.Clone(valid)
				replaced[3] = WithWriter(nil)
				return replaced
			},
			want: "skippable writer",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := NewFactory(tc.options()...)
			if err == nil {
				t.Fatal("NewFactory accepted a factory without a dependency")
			}
			if f != nil {
				t.Errorf("NewFactory returned a factory beside the error: %v", f)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("NewFactory error %q does not name %q", err, tc.want)
			}
		})
	}
	t.Run("full factory passes its dependencies to every bound skipper", func(t *testing.T) {
		runner := &scriptedRunner{}
		f, fakes := newUnitFactory(t, runner, "vision-model", "/tmp/clai")
		for _, unit := range []series.ScanUnit{
			skipperUnit("a-1", "a-2"),
			skipperUnit("b-1", "b-2"),
		} {
			episodeID := unit.Episodes[0].ID
			runner.script = func(_ context.Context, set runToolSet) error {
				if _, err := set.call(findToolName, nil); err != nil {
					return err
				}
				if _, err := set.call(renderToolName, renderInput(episodeID, 12)); err != nil {
					return err
				}
				_, err := set.call(writeToolName, annotationSet(episodeID))
				return err
			}
			bound, err := f.Bind(unit)
			if err != nil {
				t.Fatalf("Bind %s: %v", episodeID, err)
			}
			if err := bound.AnalyzeSeries(context.Background()); err != nil {
				t.Fatalf("AnalyzeSeries %s: %v", episodeID, err)
			}
		}
		fake := fakes.series
		if len(fake.ensured) != 4 {
			t.Errorf("fingerprinter got %d episodes, want 4", len(fake.ensured))
		}
		if fake.scans != 2 {
			t.Errorf("scanner ran %d times, want 2", fake.scans)
		}
		if len(fake.renderCalls) != 2 {
			t.Errorf("renderer ran %d times, want 2", len(fake.renderCalls))
		}
		if writes := fakes.writer.accepted(); len(writes) != 2 {
			t.Errorf("writer accepted %d sets, want 2", len(writes))
		}
	})
}

// stubQuerier is the model seam of the production runner test: it records the
// chat it was given and answers with the configured chat.
type stubQuerier struct {
	answer models.Chat
	err    error

	chats []models.Chat
}

// Query records the chat and answers the configured chat or error.
func (q *stubQuerier) Query(_ context.Context, chat models.Chat) (models.Chat, error) {
	q.chats = append(q.chats, chat)
	if q.err != nil {
		return models.Chat{}, q.err
	}
	return q.answer, nil
}

// stubTool is a named tool the runner only offers: calling it answers nothing.
type stubTool struct {
	name string
}

// Call answers the empty body.
func (s stubTool) Call(models.Input) (string, error) {
	return "", nil
}

// Specification names the tool.
func (s stubTool) Specification() models.Specification {
	return models.Specification{Name: s.name}
}

// TestSkipperFactory_DefaultRunner proves (runner.run.1), R7: the production
// runner offers only the given tools to the model and returns nil when the
// model answers.
func TestSkipperFactory_DefaultRunner(t *testing.T) {
	t.Run("offers only the given tools and returns nil on an answer", func(t *testing.T) {
		offered := []models.LLMTool{stubTool{name: "first"}, stubTool{name: "second"}}
		model := &stubQuerier{answer: models.Chat{Messages: []models.Message{
			{Role: "assistant", Content: "the season has no skippable repeats"},
		}}}
		var got runConfig
		runner := &claiRunner{
			model:     "vision-model",
			configDir: "/tmp/clai",
			newQuerier: func(_ context.Context, cfg runConfig) (querier, error) {
				got = cfg
				return model, nil
			},
		}
		if err := runner.Run(context.Background(), "look at the season", offered); err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got.model != "vision-model" || got.configDir != "/tmp/clai" {
			t.Errorf("run offered model %q config dir %q", got.model, got.configDir)
		}
		if got.prompt != "look at the season" {
			t.Errorf("run offered prompt %q", got.prompt)
		}
		if len(got.tools) != len(offered) {
			t.Fatalf("run offered %d tools, want only the %d given", len(got.tools), len(offered))
		}
		for index, tool := range got.tools {
			if tool.Specification().Name != offered[index].Specification().Name {
				t.Errorf("tool %d is %q, want %q", index,
					tool.Specification().Name, offered[index].Specification().Name)
			}
		}
		if len(model.chats) != 1 {
			t.Fatalf("model queried %d times, want exactly 1", len(model.chats))
		}
	})
	t.Run("a model error is returned", func(t *testing.T) {
		wantErr := errors.New("model unreachable")
		runner := &claiRunner{
			model:     "vision-model",
			configDir: "/tmp/clai",
			newQuerier: func(context.Context, runConfig) (querier, error) {
				return &stubQuerier{err: wantErr}, nil
			},
		}
		err := runner.Run(context.Background(), "look at the season", nil)
		if !errors.Is(err, wantErr) {
			t.Fatalf("Run error %v, want it to wrap %v", err, wantErr)
		}
	})
	t.Run("a run without an answer is an error", func(t *testing.T) {
		runner := &claiRunner{
			model:     "vision-model",
			configDir: "/tmp/clai",
			newQuerier: func(context.Context, runConfig) (querier, error) {
				return &stubQuerier{answer: models.Chat{Messages: []models.Message{
					{Role: "user", Content: "look at the season"},
				}}}, nil
			},
		}
		if err := runner.Run(context.Background(), "look at the season", nil); err == nil {
			t.Fatal("Run returned nil for a chat without an assistant answer")
		}
	})
	t.Run("the production runner is a clai runner", func(t *testing.T) {
		runner := newClaiRunner("vision-model", "/tmp/clai")
		clai, ok := runner.(*claiRunner)
		if !ok {
			t.Fatalf("newClaiRunner returned %T, want *claiRunner", runner)
		}
		if clai.newQuerier == nil {
			t.Error("the production runner has no querier seam")
		}
	})
	t.Run("a model the clai agent cannot set up fails the run", func(t *testing.T) {
		seam, err := newClaiQuerier(context.Background(), runConfig{
			model:     "kinoview-no-such-model",
			configDir: filepath.Join(t.TempDir(), "clai"),
			prompt:    "look at the season",
		})
		if err == nil {
			t.Fatalf("newClaiQuerier returned %T for an unknown model, want a setup error", seam)
		}
	})
}

// TestProgressLog proves the model-run handler renders one clai message record
// as one skipper progress line: the kind, the tool when there is one, and the
// compacted message text.
func TestProgressLog(t *testing.T) {
	cases := []struct {
		name  string
		attrs []any
		want  []string
	}{
		{
			name:  "a tool message names the tool",
			attrs: []any{"kind", "tool_call", "text", "series\nfind repeats", "tool", "series_find_repeats"},
			want:  []string{"skipper: model tool_call series_find_repeats: series find repeats"},
		},
		{
			name:  "a message without a tool",
			attrs: []any{"kind", "final_answer", "text", "the season has no repeats"},
			want:  []string{"skipper: model final_answer: the season has no repeats"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t, func() {
				slog.New(progressLog{}).InfoContext(context.Background(), "clai message", tc.attrs...)
			})
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("progress log %q does not contain %q", out, want)
				}
			}
		})
	}
	t.Run("the handler ignores attrs and groups", func(t *testing.T) {
		h := progressLog{}.WithGroup("group").WithAttrs([]slog.Attr{slog.String("unit", "alpha")})
		if !h.Enabled(context.Background(), slog.LevelInfo) {
			t.Error("the derived handler disabled an info record")
		}
		if _, ok := h.(progressLog); !ok {
			t.Errorf("derived handler = %T, want progressLog", h)
		}
	})
}

// compile-time proof that the series values the unit tests pass into WithSeries
// are the three seams the skipper reads.
var (
	_ series.Fingerprinter   = (*fakeSeries)(nil)
	_ series.Scanner         = (*fakeSeries)(nil)
	_ series.FrameRenderer   = (*fakeSeries)(nil)
	_ agents.SkippableWriter = (*fakeWriter)(nil)
)
