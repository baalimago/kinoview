package stream

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/baalimago/kinoview/internal/model"
)

type cueRunner struct {
	mediaProbes int
	ffmpegRuns  int
	failExtract bool
}

func (r *cueRunner) Output(_ context.Context, name string, _ ...string) ([]byte, error) {
	if name != "ffprobe" {
		return nil, errors.New("unexpected output command")
	}
	r.mediaProbes++
	return []byte(`{"streams":[
		{"index":0,"codec_type":"video","codec_name":"h264","width":1920,"height":1080,"duration":"12.0"},
		{"index":2,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","duration":"12.0"}
	]}`), nil
}

func (r *cueRunner) Run(_ context.Context, name string, args ...string) error {
	if name != "ffmpeg" {
		return errors.New("unexpected run command")
	}
	r.ffmpegRuns++
	if r.failExtract {
		r.failExtract = false
		return errors.New("extraction failed")
	}
	return os.WriteFile(args[len(args)-1], tinySUP(), 0o644)
}

func tinySUP() []byte {
	presentation := []byte{0, 4, 0, 2, 0, 0, 1, 0, 0, 0, 1, 0, 1, 0, 0, 0, 0, 0, 0}
	palette := []byte{0, 0, 1, 235, 128, 128, 255}
	object := []byte{0, 1, 0, 0xc0, 0, 0, 8, 0, 2, 0, 1, 1, 1, 0, 0}
	clearPresentation := []byte{0, 4, 0, 2, 0, 0, 2, 0, 0, 0, 0}
	data := makePGSSegment(pgsPresentationSegment, 0, presentation)
	data = append(data, makePGSSegment(pgsPaletteSegment, 0, palette)...)
	data = append(data, makePGSSegment(pgsObjectSegment, 0, object)...)
	data = append(data, makePGSSegment(pgsEndSegment, 0, nil)...)
	data = append(data, makePGSSegment(pgsPresentationSegment, 90000, clearPresentation)...)
	return append(data, makePGSSegment(pgsEndSegment, 90000, nil)...)
}

func TestCueSheetCaches(t *testing.T) {
	runner := &cueRunner{}
	m, err := NewManager(WithStoragePath(t.TempDir()), withRunner(runner))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	item := model.Item{ID: "episode", Name: "episode.mkv", Path: "episode.mkv"}
	first, err := m.CueSheet(item, 2)
	if err != nil {
		t.Fatalf("first CueSheet: %v", err)
	}
	second, err := m.CueSheet(item, 2)
	if err != nil {
		t.Fatalf("cached CueSheet: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("cached sheet = %#v, want %#v", second, first)
	}
	for i, cue := range first.Cues {
		if cue.End <= cue.Start || (i > 0 && first.Cues[i-1].End > cue.Start) {
			t.Fatalf("cue intervals overlap or do not increase: %#v", first.Cues)
		}
	}
	if runner.mediaProbes != 1 || runner.ffmpegRuns != 1 {
		t.Fatalf("commands media=%d ffmpeg=%d, want one each", runner.mediaProbes, runner.ffmpegRuns)
	}
}

func TestCueSheetRegeneratesStaleCache(t *testing.T) {
	storePath := t.TempDir()
	cacheDir := filepath.Join(storePath, "episode_2_cues")
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		t.Fatalf("mkdir stale cache: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "cues.json"), []byte(`{"version":1,"width":1920,"height":1080,"cues":[]}`), 0o644); err != nil {
		t.Fatalf("write stale manifest: %v", err)
	}
	runner := &cueRunner{}
	m, err := NewManager(WithStoragePath(storePath), withRunner(runner))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := m.CueSheet(model.Item{ID: "episode", Name: "episode.mkv", Path: "episode.mkv"}, 2); err != nil {
		t.Fatalf("CueSheet: %v", err)
	}
	if runner.ffmpegRuns != 1 {
		t.Fatalf("ffmpeg runs = %d, want 1", runner.ffmpegRuns)
	}
	data, err := os.ReadFile(filepath.Join(cacheDir, "cues.json"))
	if err != nil {
		t.Fatalf("read regenerated manifest: %v", err)
	}
	if !bytes.Contains(data, []byte(`"version":2`)) {
		t.Fatalf("manifest = %s", data)
	}
}

func TestCueSheetExtractionFailureRetries(t *testing.T) {
	storePath := t.TempDir()
	runner := &cueRunner{failExtract: true}
	m, err := NewManager(WithStoragePath(storePath), withRunner(runner))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	item := model.Item{ID: "retry", Name: "episode.mkv", Path: "episode.mkv"}
	if _, err := m.CueSheet(item, 2); err == nil {
		t.Fatal("first CueSheet succeeded, want extraction error")
	}
	manifest := filepath.Join(storePath, "retry_2_cues", "cues.json")
	if _, err := os.Stat(manifest); !os.IsNotExist(err) {
		t.Fatalf("failed extraction left cues.json: %v", err)
	}
	if _, err := m.CueSheet(item, 2); err != nil {
		t.Fatalf("retry CueSheet: %v", err)
	}
	if runner.ffmpegRuns != 2 {
		t.Fatalf("ffmpeg runs = %d, want 2", runner.ffmpegRuns)
	}
}

func TestCueImagePathRejectsTraversal(t *testing.T) {
	m, err := NewManager(WithStoragePath(t.TempDir()))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if _, err := m.CueImagePath(model.Item{ID: "item"}, 2, "../secret.png"); err == nil {
		t.Fatal("CueImagePath accepted traversal")
	}
}
