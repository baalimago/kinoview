package serve

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/baalimago/kinoview/internal/model"
)

// skipperCommand is a command parsed with the skipper flags and every other agent
// off, so Setup wires the skipper and nothing else.
func skipperCommand(t *testing.T, args ...string) *command {
	t.Helper()
	withoutCredentials(t)
	c := Command()
	fs := c.Flagset()
	if err := fs.Parse(args); err != nil {
		t.Fatalf("parse %v: %v", args, err)
	}
	c.configDir = new(t.TempDir())
	c.cacheDir = new(t.TempDir())
	empty := ""
	c.classificationModel = &empty
	c.recommenderModel = &empty
	c.butlerModel = &empty
	c.conciergeModel = &empty
	*c.classificationWorkers = 1
	*c.classificationRate = 0
	*c.classificationStartupCooldown = 0
	return c
}

// seedStoredEpisode writes one media file and its store record under the
// command's config dir, so the store knows an item the skip route can answer
// for.
func seedStoredEpisode(t *testing.T, configDir string) model.Item {
	t.Helper()
	mediaDir := t.TempDir()
	name := "Stargate S01E01.mkv"
	mediaPath := filepath.Join(mediaDir, name)
	if err := os.WriteFile(mediaPath, []byte("episode bytes for "+name), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	item := model.Item{
		ID:       "stargate-s01e01",
		Name:     name,
		Path:     mediaPath,
		MIMEType: "video/x-matroska",
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal item: %v", err)
	}
	storeDir := filepath.Join(configDir, "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatalf("create store dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(storeDir, item.ID), raw, 0o644); err != nil {
		t.Fatalf("write store record: %v", err)
	}
	return item
}

// TestServe_SkipperFlagsRegistered pins the three skipper flags the README names:
// -skipper defaults to off, -skipperInterval to 1h and -skipperTimeout to 60m.
func TestServe_SkipperFlagsRegistered(t *testing.T) {
	c := Command()
	fs := c.Flagset()
	for _, name := range []string{"skipper", "skipperInterval", "skipperTimeout"} {
		if fs.Lookup(name) == nil {
			t.Fatalf("the flagset has no -%s flag", name)
		}
	}
	if err := fs.Parse([]string{}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if *c.skipperModel != "" {
		t.Errorf("-skipper = %q, want the empty default (off)", *c.skipperModel)
	}
	if *c.skipperInterval != time.Hour {
		t.Errorf("-skipperInterval = %v, want 1h", *c.skipperInterval)
	}
	if *c.skipperTimeout != 60*time.Minute {
		t.Errorf("-skipperTimeout = %v, want 60m", *c.skipperTimeout)
	}
}

// TestServe_SkipperFlagOffNoRuntime proves (newruntime.1), (newfactory.1), E5:
// with no -skipper Setup builds no factory, no runtime and no tick
// goroutine, so no model call can happen.
func TestServe_SkipperFlagOffNoRuntime(t *testing.T) {
	c := skipperCommand(t, "-skipper", "")
	if err := c.Setup(context.Background()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if c.skipperFactory != nil {
		t.Errorf("Setup built a skipper factory with no -skipper: %v", c.skipperFactory)
	}
	if c.skipperRuntime != nil {
		t.Errorf("Setup built a skipper runtime with no -skipper: %v", c.skipperRuntime)
	}
	ctx := t.Context()
	c.startSkipperRuntime(ctx)
	if c.skipperRunning {
		t.Error("startSkipperRuntime started a tick loop with no skipper runtime")
	}
}

// TestServe_SkipperRuntimeStartsWhenModelled pins the other half of E5: with
// -skipper set Setup builds the runtime and startSkipperRuntime starts its
// loop, which exits on a done context without ticking.
func TestServe_SkipperRuntimeStartsWhenModelled(t *testing.T) {
	c := skipperCommand(t, "-skipper", "vision-model")
	if err := c.Setup(context.Background()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if c.skipperFactory == nil || c.skipperRuntime == nil {
		t.Fatalf("Setup built factory %v and runtime %v, want both with -skipper set",
			c.skipperFactory, c.skipperRuntime)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.startSkipperRuntime(ctx)
	if !c.skipperRunning {
		t.Error("startSkipperRuntime did not start the loop of a configured skipper")
	}
}

// TestSeriesRunner pins the process seam serve hands the frame renderer: stdout
// comes back on success, a failure carries the child's stderr, and Pipe streams
// a command the wait func reaps.
func TestSeriesRunner(t *testing.T) {
	ctx := context.Background()
	out, err := seriesRunner{}.Output(ctx, "/bin/sh", "-c", "echo rendered")
	if err != nil {
		t.Fatalf("Output of a succeeding command: %v", err)
	}
	if string(out) != "rendered\n" {
		t.Errorf("Output = %q, want %q", out, "rendered\n")
	}
	_, err = seriesRunner{}.Output(ctx, "/bin/sh", "-c", "echo boom >&2; exit 2")
	if err == nil {
		t.Fatal("Output of a failing command returned no error")
	}
	if !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "exit status 2") {
		t.Errorf("Output error = %v, want it to carry the exit status and the child's stderr", err)
	}

	stdout, wait, err := seriesRunner{}.Pipe(ctx, "/bin/sh", "-c", "echo piped")
	if err != nil {
		t.Fatalf("Pipe: %v", err)
	}
	raw, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatalf("read the piped stdout: %v", err)
	}
	if err := wait(); err != nil {
		t.Fatalf("wait of a succeeding pipeline: %v", err)
	}
	if string(raw) != "piped\n" {
		t.Errorf("Pipe stdout = %q, want %q", raw, "piped\n")
	}

	stdout, wait, err = seriesRunner{}.Pipe(ctx, "/bin/sh", "-c", "echo nope >&2; exit 3")
	if err != nil {
		t.Fatalf("Pipe of a failing command: %v", err)
	}
	if _, err := io.ReadAll(stdout); err != nil {
		t.Fatalf("read the failing pipeline's stdout: %v", err)
	}
	if err := wait(); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Errorf("wait error = %v, want the child's stderr", err)
	}
}

// TestServe_SkipRouteMountedEitherWay proves E5: the skippable read route
// answers on the serve mux whether or not the skipper is configured.
func TestServe_SkipRouteMountedEitherWay(t *testing.T) {
	cases := []struct {
		name  string
		model string
	}{
		{name: "skipper off", model: ""},
		{name: "skipper on", model: "vision-model"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := skipperCommand(t, "-skipper", tc.model)
			item := seedStoredEpisode(t, *c.configDir)
			if err := c.Setup(context.Background()); err != nil {
				t.Fatalf("Setup: %v", err)
			}
			if gotRuntime := c.skipperRuntime != nil; gotRuntime != (tc.model != "") {
				t.Errorf("skipper runtime present = %v, want %v", gotRuntime, tc.model != "")
			}
			mux, err := c.setupMux()
			if err != nil {
				t.Fatalf("setupMux: %v", err)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/gallery/skippable/"+item.ID, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /gallery/skippable/%s = %d, want 200", item.ID, rec.Code)
			}
			if got, want := rec.Body.String(), `{"segments":[]}`; got != want {
				t.Errorf("body = %s, want %s", got, want)
			}
		})
	}
}
