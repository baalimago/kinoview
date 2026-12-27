package series

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

// fingerprinterImpl is one implementation of the fingerprinter contract. Every
// contract test runs against each implementation, including fakes.
type fingerprinterImpl struct {
	name string
	new  func(Extractor, Params, string) (Fingerprinter, error)
}

func fingerprinterImplementations() []fingerprinterImpl {
	return []fingerprinterImpl{
		{name: "NewFingerprinter", new: NewFingerprinter},
	}
}

// fakeExtractor is the Extractor every fingerprinter contract test decodes
// through: it returns the configured spans, counts its calls and can fail.
type fakeExtractor struct {
	mu    sync.Mutex
	spans []AudioSpan
	err   error
	calls int
}

func (f *fakeExtractor) Extract(_ context.Context, _ string, _ Window) ([]AudioSpan, error) {
	f.mu.Lock()
	f.calls++
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.spans, nil
}

func (f *fakeExtractor) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fingerprintModTime is the file identity every contract episode carries.
var fingerprintModTime = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

// tone returns seconds of a sine at freq Hz, sampled at rate, at half scale.
func tone(seconds, freq float64, rate int) []int16 {
	pcm := make([]int16, int(math.Round(seconds*float64(rate))))
	for i := range pcm {
		pcm[i] = int16(math.Round(0.5 * 32767 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate))))
	}
	return pcm
}

// silenceSamples returns seconds of digital silence at rate.
func silenceSamples(seconds float64, rate int) []int16 {
	return make([]int16, int(math.Round(seconds*float64(rate))))
}

func testEpisode(id string) Episode {
	return Episode{
		ID:      id,
		Name:    id + ".mkv",
		Path:    "/media/" + id + ".mkv",
		Size:    1024,
		ModTime: fingerprintModTime,
		Season:  1,
		Episode: 1,
	}
}

func mustFingerprinter(t *testing.T, impl fingerprinterImpl, ext Extractor, p Params, cacheDir string) Fingerprinter {
	t.Helper()
	fp, err := impl.new(ext, p, cacheDir)
	if err != nil {
		t.Fatalf("NewFingerprinter: %v", err)
	}
	return fp
}

// fingerprintOf runs one episode through a fresh fingerprinter over its own
// cache directory and returns the fingerprint.
func fingerprintOf(t *testing.T, impl fingerprinterImpl, p Params, id string, span AudioSpan) Fingerprint {
	t.Helper()
	fp := mustFingerprinter(t, impl, &fakeExtractor{spans: []AudioSpan{span}}, p, t.TempDir())
	got, err := fp.Ensure(context.Background(), testEpisode(id))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	return got
}

func fingerprintCachePath(cacheDir, itemID string) string {
	return filepath.Join(cacheDir, "series", "fingerprints", itemID+".json")
}

func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %q: %v", path, err)
	}
	return raw
}

func dirEntryNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir %q: %v", dir, err)
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names
}

// peakBand is the index of the largest component of a band vector.
func peakBand(vector []float32) int {
	best := 0
	for i, value := range vector {
		if value > vector[best] {
			best = i
		}
	}
	return best
}

func vectorNorm(vector []float32) float64 {
	sum := 0.0
	for _, value := range vector {
		sum += float64(value) * float64(value)
	}
	return math.Sqrt(sum)
}

func TestFingerprinterContract_FrameGrid(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.1 frames sit every 0.25 s from 0 and never overflow the audio", func(t *testing.T) {
				p := DefaultParams()
				ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(3, 440, p.SampleRate)}}}
				fp := mustFingerprinter(t, impl, ext, p, t.TempDir())

				got, err := fp.Ensure(context.Background(), testEpisode("ep1"))
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				if len(got.Frames) != 11 {
					t.Fatalf("expected 11 frames over 3 s of audio, got %d", len(got.Frames))
				}
				for i, frame := range got.Frames {
					want := float64(i) * p.HopSec
					if frame.AtSec != want {
						t.Fatalf("frame %d: AtSec = %v, want %v", i, frame.AtSec, want)
					}
					if frame.AtSec+p.FrameWindowSec > 3.0 {
						t.Fatalf("frame %d: the window [%v, %v) runs past the 3 s of audio", i, frame.AtSec, frame.AtSec+p.FrameWindowSec)
					}
				}
				if got := ext.callCount(); got != 1 {
					t.Fatalf("expected the episode to be decoded once, got %d decodes", got)
				}
			})
		})
	}
}

func TestFingerprinterContract_Silence(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.1 a window below min RMS is silent with a nil vector and a louder one is a unit vector", func(t *testing.T) {
				p := DefaultParams()
				ext := &fakeExtractor{spans: []AudioSpan{
					{StartSec: 0, PCM: silenceSamples(1, p.SampleRate)},
					{StartSec: 30, PCM: tone(1, 440, p.SampleRate)},
				}}
				fp := mustFingerprinter(t, impl, ext, p, t.TempDir())

				first, err := fp.Ensure(context.Background(), testEpisode("ep1"))
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				if len(first.Frames) != 6 {
					t.Fatalf("expected 3 silent and 3 tone frames, got %d", len(first.Frames))
				}
				for i, frame := range first.Frames {
					if frame.AtSec < 30 {
						if !frame.Silent {
							t.Fatalf("frame %d at %v: expected a silent frame", i, frame.AtSec)
						}
						if frame.Vector != nil {
							t.Fatalf("frame %d at %v: expected a nil vector, got %v", i, frame.AtSec, frame.Vector)
						}
						if frame.RMS >= p.MinRMS {
							t.Fatalf("frame %d at %v: RMS %v is below the %v threshold yet not silent", i, frame.AtSec, frame.RMS, p.MinRMS)
						}
						continue
					}
					if frame.Silent {
						t.Fatalf("frame %d at %v: 440 Hz tone marked silent", i, frame.AtSec)
					}
					if len(frame.Vector) != p.Bands {
						t.Fatalf("frame %d at %v: vector has %d entries, want %d", i, frame.AtSec, len(frame.Vector), p.Bands)
					}
					if norm := vectorNorm(frame.Vector); math.Abs(norm-1) > 1e-4 {
						t.Fatalf("frame %d at %v: vector norm = %v, want 1", i, frame.AtSec, norm)
					}
				}

				// the cached copy of the same timeline keeps silent frames silent with no vector
				again, err := fp.Ensure(context.Background(), testEpisode("ep1"))
				if err != nil {
					t.Fatalf("Ensure from cache: %v", err)
				}
				if calls := ext.callCount(); calls != 1 {
					t.Fatalf("expected the second Ensure to decode nothing, got %d decodes", calls)
				}
				if !reflect.DeepEqual(first.Frames, again.Frames) {
					t.Fatalf("the cached timeline differs:\nfirst  %+v\nsecond %+v", first.Frames, again.Frames)
				}
			})

			t.Run("fingerprinter.ensure.1 a flat spectrum yields Bands entries instead of a division by zero", func(t *testing.T) {
				p := DefaultParams()
				flat := make([]int16, p.SampleRate)
				for i := range flat {
					flat[i] = 500
				}
				got := fingerprintOf(t, impl, p, "flat", AudioSpan{StartSec: 0, PCM: flat})
				if len(got.Frames) != 3 {
					t.Fatalf("expected 3 frames over 1 s of audio, got %d", len(got.Frames))
				}
				for i, frame := range got.Frames {
					if frame.Silent {
						t.Fatalf("frame %d: a loud flat spectrum marked silent", i)
					}
					if len(frame.Vector) != p.Bands {
						t.Fatalf("frame %d: vector has %d entries, want %d", i, len(frame.Vector), p.Bands)
					}
					for j, value := range frame.Vector {
						if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
							t.Fatalf("frame %d: vector entry %d = %v, want a finite number", i, j, value)
						}
					}
				}
			})
		})
	}
}

func TestFingerprinterContract_BandLayout(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.1 a 100 Hz tone and a 3000 Hz tone peak in different bands inside 0..Bands-1", func(t *testing.T) {
				p := DefaultParams()
				low := fingerprintOf(t, impl, p, "low", AudioSpan{StartSec: 0, PCM: tone(1, 100, p.SampleRate)})
				high := fingerprintOf(t, impl, p, "high", AudioSpan{StartSec: 0, PCM: tone(1, 3000, p.SampleRate)})

				lowBand := peakBand(low.Frames[0].Vector)
				highBand := peakBand(high.Frames[0].Vector)
				if lowBand == highBand {
					t.Fatalf("expected different peak bands, both 100 Hz and 3000 Hz peaked in band %d", lowBand)
				}
				if lowBand < 0 || lowBand >= p.Bands || highBand < 0 || highBand >= p.Bands {
					t.Fatalf("expected peak bands inside 0..%d, got %d and %d", p.Bands-1, lowBand, highBand)
				}
				if lowBand >= highBand {
					t.Fatalf("expected 100 Hz (band %d) below 3000 Hz (band %d)", lowBand, highBand)
				}
			})
		})
	}
}

func TestFingerprinterContract_CacheHit(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.3 a cached fingerprint with the same identity costs no decode", func(t *testing.T) {
				p := DefaultParams()
				cacheDir := t.TempDir()
				ep := testEpisode("ep1")
				ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, p.SampleRate)}}}
				fp := mustFingerprinter(t, impl, ext, p, cacheDir)

				first, err := fp.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				second, err := fp.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure again: %v", err)
				}
				if got := ext.callCount(); got != 1 {
					t.Fatalf("expected the second Ensure to decode nothing, got %d decodes", got)
				}
				if !reflect.DeepEqual(first.Frames, second.Frames) {
					t.Fatalf("expected the cached frames to equal the decoded frames:\nfirst  %+v\nsecond %+v", first.Frames, second.Frames)
				}

				freshExt := &fakeExtractor{err: errors.New("the extractor must not run on a cache hit")}
				other := mustFingerprinter(t, impl, freshExt, p, cacheDir)
				third, err := other.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure through a fresh instance: %v", err)
				}
				if got := freshExt.callCount(); got != 0 {
					t.Fatalf("expected a fresh instance to serve the cache, got %d decodes", got)
				}
				if !reflect.DeepEqual(first.Frames, third.Frames) {
					t.Fatalf("expected the disk cache frames to equal the decoded frames:\nfirst %+v\nthird %+v", first.Frames, third.Frames)
				}
			})
		})
	}
}

func TestFingerprinterContract_CacheMiss(t *testing.T) {
	t.Parallel()
	type change struct {
		name   string
		mutate func(*Params, *Episode)
	}
	cases := []change{
		{name: "version", mutate: func(p *Params, _ *Episode) { p.FingerprintVersion++ }},
		{name: "item id", mutate: func(_ *Params, ep *Episode) { ep.ID = "ep2" }},
		{name: "size", mutate: func(_ *Params, ep *Episode) { ep.Size++ }},
		{name: "mtime", mutate: func(_ *Params, ep *Episode) { ep.ModTime = ep.ModTime.Add(time.Second) }},
		{name: "window", mutate: func(p *Params, _ *Episode) { p.Window = Window{HeadSec: 8, TailSec: 4} }},
	}
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run("fingerprinter.ensure.3 fingerprinter.ensure.7 a changed "+tc.name+" forces a new decode", func(t *testing.T) {
					p := DefaultParams()
					ep := testEpisode("ep1")
					cacheDir := t.TempDir()
					ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, p.SampleRate)}}}
					first := mustFingerprinter(t, impl, ext, p, cacheDir)
					if _, err := first.Ensure(context.Background(), ep); err != nil {
						t.Fatalf("Ensure: %v", err)
					}
					if got := ext.callCount(); got != 1 {
						t.Fatalf("expected one decode for the first request, got %d", got)
					}

					changedParams, changedEp := p, ep
					tc.mutate(&changedParams, &changedEp)
					second := mustFingerprinter(t, impl, ext, changedParams, cacheDir)
					got, err := second.Ensure(context.Background(), changedEp)
					if err != nil {
						t.Fatalf("Ensure after the %s change: %v", tc.name, err)
					}
					if n := ext.callCount(); n != 2 {
						t.Fatalf("expected the %s change to force a decode, got %d decodes in total", tc.name, n)
					}
					if got.Version != changedParams.FingerprintVersion {
						t.Fatalf("Version = %d, want %d", got.Version, changedParams.FingerprintVersion)
					}
					if got.ItemID != changedEp.ID {
						t.Fatalf("ItemID = %q, want %q", got.ItemID, changedEp.ID)
					}
					if got.Size != changedEp.Size {
						t.Fatalf("Size = %d, want %d", got.Size, changedEp.Size)
					}
					if !got.ModTime.Equal(changedEp.ModTime) {
						t.Fatalf("ModTime = %v, want %v", got.ModTime, changedEp.ModTime)
					}
					if got.Window != changedParams.Window {
						t.Fatalf("Window = %+v, want %+v", got.Window, changedParams.Window)
					}
				})
			}
		})
	}
}

func TestFingerprinterContract_AtomicWrite(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.4 fingerprinter.ensure.5 the cache is replaced by rename and a failed decode leaves it byte-identical", func(t *testing.T) {
				p := DefaultParams()
				ep := testEpisode("ep1")
				cacheDir := t.TempDir()
				ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, p.SampleRate)}}}
				fp := mustFingerprinter(t, impl, ext, p, cacheDir)

				first, err := fp.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				path := fingerprintCachePath(cacheDir, ep.ID)
				before := readFileBytes(t, path)
				if names := dirEntryNames(t, filepath.Dir(path)); !slices.Equal(names, []string{"ep1.json"}) {
					t.Fatalf("expected only the cache file after the write, got %v", names)
				}
				var cached Fingerprint
				if err := json.Unmarshal(before, &cached); err != nil {
					t.Fatalf("expected the written cache file to be complete JSON: %v", err)
				}
				if !reflect.DeepEqual(cached.Frames, first.Frames) {
					t.Fatalf("the written cache file holds different frames than Ensure returned")
				}

				failing := &fakeExtractor{err: errors.New("ffmpeg: /media/ep1.mkv: Invalid data found")}
				failed := mustFingerprinter(t, impl, failing, p, cacheDir)
				moved := ep
				moved.ModTime = ep.ModTime.Add(time.Second) // a miss: same item, new file identity
				if _, err := failed.Ensure(context.Background(), moved); err == nil {
					t.Fatal("expected an error from the failed decode")
				}
				after := readFileBytes(t, path)
				if !bytes.Equal(before, after) {
					t.Fatalf("the failed decode changed the cache file (%d bytes, was %d)", len(after), len(before))
				}
				if names := dirEntryNames(t, filepath.Dir(path)); !slices.Equal(names, []string{"ep1.json"}) {
					t.Fatalf("expected no temp file left behind, got %v", names)
				}

				second, err := failed.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure for the still-cached identity: %v", err)
				}
				if got := failing.callCount(); got != 1 {
					t.Fatalf("expected the cached identity to cost no further decode, got %d decodes", got)
				}
				if !reflect.DeepEqual(first.Frames, second.Frames) {
					t.Fatalf("expected the first fingerprint back from cache:\nfirst  %+v\nsecond %+v", first.Frames, second.Frames)
				}
			})
		})
	}
}

func TestFingerprinterContract_CorruptCache(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.4 a cache file truncated to half its bytes is decoded again and replaced", func(t *testing.T) {
				p := DefaultParams()
				ep := testEpisode("ep1")
				cacheDir := t.TempDir()
				ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, p.SampleRate)}}}
				fp := mustFingerprinter(t, impl, ext, p, cacheDir)

				first, err := fp.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				path := fingerprintCachePath(cacheDir, ep.ID)
				before := readFileBytes(t, path)
				if err := os.WriteFile(path, before[:len(before)/2], 0o644); err != nil {
					t.Fatalf("truncate the cache file: %v", err)
				}

				second, err := fp.Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("Ensure over the corrupt cache: %v", err)
				}
				if got := ext.callCount(); got != 2 {
					t.Fatalf("expected the corrupt cache to force a decode, got %d decodes", got)
				}
				if !reflect.DeepEqual(first.Frames, second.Frames) {
					t.Fatalf("expected the corrupt cache to be treated as a miss:\nfirst  %+v\nsecond %+v", first.Frames, second.Frames)
				}
				replaced := readFileBytes(t, path)
				var cached Fingerprint
				if err := json.Unmarshal(replaced, &cached); err != nil {
					t.Fatalf("expected the replaced cache file to be complete JSON: %v", err)
				}
				if !reflect.DeepEqual(cached.Frames, first.Frames) {
					t.Fatalf("the replaced cache file holds different frames than Ensure returned")
				}
				if names := dirEntryNames(t, filepath.Dir(path)); !slices.Equal(names, []string{"ep1.json"}) {
					t.Fatalf("expected no temp file left behind, got %v", names)
				}
			})
		})
	}
}

func TestFingerprinterContract_TailTimestamps(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.2 tail frames carry the absolute media time of their window", func(t *testing.T) {
				p := DefaultParams()
				p.Window = Window{HeadSec: 4, TailSec: 4}
				ext := &fakeExtractor{spans: []AudioSpan{
					{StartSec: 0, PCM: tone(4, 440, p.SampleRate)},
					{StartSec: 96, PCM: tone(4, 440, p.SampleRate)},
				}}
				fp := mustFingerprinter(t, impl, ext, p, t.TempDir())

				got, err := fp.Ensure(context.Background(), testEpisode("ep1"))
				if err != nil {
					t.Fatalf("Ensure: %v", err)
				}
				if len(got.Frames) != 30 {
					t.Fatalf("expected 15 head and 15 tail frames, got %d", len(got.Frames))
				}
				if got.Frames[0].AtSec != 0 {
					t.Fatalf("expected the head timeline to start at 0, got %v", got.Frames[0].AtSec)
				}
				tail := got.Frames[15:]
				if tail[0].AtSec != 96 {
					t.Fatalf("expected the tail frames to start at 96 s, not %v", tail[0].AtSec)
				}
				if tail[len(tail)-1].AtSec != 99.5 {
					t.Fatalf("expected the tail frames to end at 99.5 s, got %v", tail[len(tail)-1].AtSec)
				}
				for i, frame := range tail {
					if want := 96 + float64(i)*p.HopSec; frame.AtSec != want {
						t.Fatalf("tail frame %d: AtSec = %v, want %v", i, frame.AtSec, want)
					}
				}
			})
		})
	}
}

func TestFingerprinterContract_Deterministic(t *testing.T) {
	t.Parallel()
	for _, impl := range fingerprinterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("fingerprinter.ensure.6 two fresh instances over one file return identical frames and cache bytes", func(t *testing.T) {
				p := DefaultParams()
				ep := testEpisode("ep1")
				spans := func() []AudioSpan {
					return []AudioSpan{{StartSec: 0, PCM: tone(1, 440, p.SampleRate)}}
				}
				firstDir, secondDir := t.TempDir(), t.TempDir()

				first, err := mustFingerprinter(t, impl, &fakeExtractor{spans: spans()}, p, firstDir).Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("first Ensure: %v", err)
				}
				second, err := mustFingerprinter(t, impl, &fakeExtractor{spans: spans()}, p, secondDir).Ensure(context.Background(), ep)
				if err != nil {
					t.Fatalf("second Ensure: %v", err)
				}
				if !reflect.DeepEqual(first.Frames, second.Frames) {
					t.Fatalf("expected identical frames from two fresh instances:\nfirst  %+v\nsecond %+v", first.Frames, second.Frames)
				}
				firstBytes := readFileBytes(t, fingerprintCachePath(firstDir, ep.ID))
				secondBytes := readFileBytes(t, fingerprintCachePath(secondDir, ep.ID))
				if !bytes.Equal(firstBytes, secondBytes) {
					t.Fatalf("expected byte-identical cache files, got %d and %d bytes", len(firstBytes), len(secondBytes))
				}
			})
		})
	}
}
