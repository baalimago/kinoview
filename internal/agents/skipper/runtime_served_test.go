package skipper

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/baalimago/kinoview/internal/media"
	"github.com/baalimago/kinoview/internal/media/storage"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// seriesStubRunner answers the series decoders without a child process: the
// duration probe answers two seconds of media and the decode two seconds of
// silence, so the fingerprinter runs its real frame timeline over silent frames.
type seriesStubRunner struct{}

func (seriesStubRunner) Output(_ context.Context, name string, _ ...string) ([]byte, error) {
	if name == "ffprobe" {
		return []byte("2\n"), nil
	}
	return []byte{0xff, 0xd8, 0xff, 0xd9}, nil
}

func (seriesStubRunner) Pipe(context.Context, string, ...string) (io.ReadCloser, func() error, error) {
	pcm := make([]byte, 2*8000*2)
	return io.NopCloser(bytes.NewReader(pcm)), func() error { return nil }, nil
}

// servedEpisode writes one episode's media file and returns the item the store
// and the series group identify it by.
func servedEpisode(t *testing.T, mediaDir string, season, episode int) model.Item {
	t.Helper()
	name := fmt.Sprintf("Stargate S%02dE%02d.mkv", season, episode)
	mediaPath := filepath.Join(mediaDir, name)
	if err := os.WriteFile(mediaPath, []byte("episode bytes for "+name), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return model.Item{
		ID:       fmt.Sprintf("stargate-s%02de%02d", season, episode),
		Name:     name,
		Path:     mediaPath,
		MIMEType: "video/x-matroska",
	}
}

// skippableBody answers the served /gallery/skippable/<id> route for one id.
func skippableBody(t *testing.T, mux *http.ServeMux, id string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/gallery/skippable/"+id, nil))
	return rec.Code, rec.Body.String()
}

// TestRuntime_AcceptedWriteIsServed proves E2, K2, R4, S7: wired end to end over
// the real group, fingerprinter, scanner, renderer, tools, factory and store, a
// tick's accepted write is served by the skippable read route and a second tick
// changes nothing.
func TestRuntime_AcceptedWriteIsServed(t *testing.T) {
	ctx := context.Background()
	mediaDir := t.TempDir()
	first := servedEpisode(t, mediaDir, 1, 1)
	second := servedEpisode(t, mediaDir, 1, 2)

	store := storage.NewStore(
		storage.WithStorePath(t.TempDir()),
		storage.WithTranscodeCacheDir(t.TempDir()),
		storage.WithClassificationWorkers(1),
		storage.WithClassificationRate(0),
		storage.WithClassificationStartupCooldown(0),
		storage.WithStartupWriteDelay(0),
	)
	if _, err := store.Setup(ctx); err != nil {
		t.Fatalf("store Setup: %v", err)
	}
	for _, item := range []model.Item{first, second} {
		if err := store.Store(ctx, item); err != nil {
			t.Fatalf("store %q: %v", item.ID, err)
		}
	}
	indexer, err := media.NewIndexer(media.WithStorage(store))
	if err != nil {
		t.Fatalf("NewIndexer: %v", err)
	}
	t.Cleanup(func() { _ = indexer.Close() })
	mux := http.NewServeMux()
	mux.Handle("/gallery/", http.StripPrefix("/gallery", indexer.Handler()))

	params := series.DefaultParams()
	fp, err := series.NewFingerprinter(series.NewExtractor(params, series.WithRunner(seriesStubRunner{})), params, t.TempDir())
	if err != nil {
		t.Fatalf("NewFingerprinter: %v", err)
	}
	frames, err := series.NewFrameRenderer(seriesStubRunner{}, params)
	if err != nil {
		t.Fatalf("NewFrameRenderer: %v", err)
	}
	runner := &scriptedRunner{script: func(_ context.Context, set runToolSet) error {
		return writeSet(set, []string{first.ID})
	}}
	factory, err := NewFactory(
		WithModel("vision-model"),
		WithConfigDir(filepath.Join(t.TempDir(), "clai")),
		WithSeries(fp, series.NewScanner(params), frames),
		WithWriter(store),
		WithRunner(runner),
	)
	if err != nil {
		t.Fatalf("NewFactory: %v", err)
	}
	rt, err := New(
		WithInterval(time.Hour),
		WithTimeout(30*time.Second),
		WithStartupDelay(0),
		WithStatePath(filepath.Join(t.TempDir(), "skipper", "state.json")),
		WithItems(store),
		WithGroup(series.NewGroup()),
		WithFingerprinter(fp),
		WithSkipperFactory(factory),
		WithParams(params),
		WithSkipperVersion(testSkipperVersion),
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	unit, examined, err := rt.Tick(ctx)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	if !examined || unit.ShowName != "Stargate" || unit.Season != 1 {
		t.Fatalf("tick examined %q season %d (examined=%v), want Stargate season 1",
			unit.ShowName, unit.Season, examined)
	}
	if got := len(runner.recorded()); got != 1 {
		t.Fatalf("the run happened %d times, want 1", got)
	}

	wantWritten := `{"segments":[{"startSec":0,"endSec":45,"kind":"recap"}]}`
	code, body := skippableBody(t, mux, first.ID)
	if code != http.StatusOK || body != wantWritten {
		t.Errorf("GET /gallery/skippable/%s = %d %s, want 200 %s", first.ID, code, body, wantWritten)
	}
	wantCleared := `{"segments":[]}`
	code, body = skippableBody(t, mux, second.ID)
	if code != http.StatusOK || body != wantCleared {
		t.Errorf("GET /gallery/skippable/%s = %d %s, want 200 %s: an unlisted episode is cleared",
			second.ID, code, body, wantCleared)
	}

	if _, examined, err := rt.Tick(ctx); err != nil || examined {
		t.Fatalf("second tick = (examined=%v, err=%v), want nothing examined: the digest is recorded", examined, err)
	}
	if got := len(runner.recorded()); got != 1 {
		t.Errorf("the second tick ran the skipper: %d runs in total, want 1", got)
	}
	code, body = skippableBody(t, mux, first.ID)
	if code != http.StatusOK || body != wantWritten {
		t.Errorf("GET /gallery/skippable/%s after the second tick = %d %s, want 200 %s",
			first.ID, code, body, wantWritten)
	}
}
