package series

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// extractorImpl is one implementation of the extractor contract. Every
// contract test runs against each implementation, including fakes.
type extractorImpl struct {
	name string
	new  func(Params, CommandRunner) Extractor
}

func extractorImplementations() []extractorImpl {
	return []extractorImpl{
		{
			name: "NewExtractor",
			new:  func(p Params, r CommandRunner) Extractor { return NewExtractor(p, WithRunner(r)) },
		},
	}
}

// recordedCall is one command a fakeRunner saw.
type recordedCall struct {
	name string
	args []string
}

// fakeRunner answers the duration probe from a virtual media file and decodes
// the span the args ask for. Sample n of the virtual file is int16(n), so a
// returned span proves both its offset and that no sample repeated.
type fakeRunner struct {
	mu       sync.Mutex
	calls    []recordedCall
	duration float64
	probeOut string
	probeErr error
	pipe     func(context.Context, recordedCall) (io.ReadCloser, func() error, error)
	// maxSpanSamples caps how much audio one decode returns, so a test that
	// only needs a span's offset does not copy minutes of PCM. A zero cap
	// serves the whole span.
	maxSpanSamples int
}

func newFakeRunner(durationSec float64) *fakeRunner {
	return &fakeRunner{duration: durationSec}
}

func (f *fakeRunner) Output(_ context.Context, name string, args ...string) ([]byte, error) {
	f.record(name, args...)
	if f.probeErr != nil {
		return nil, f.probeErr
	}
	if f.probeOut != "" {
		return []byte(f.probeOut), nil
	}
	return []byte(strconv.FormatFloat(f.duration, 'f', -1, 64)), nil
}

func (f *fakeRunner) Pipe(ctx context.Context, name string, args ...string) (io.ReadCloser, func() error, error) {
	call := f.record(name, args...)
	if f.pipe != nil {
		return f.pipe(ctx, call)
	}
	return virtualPipe(call.args, f.duration, f.maxSpanSamples)
}

func (f *fakeRunner) record(name string, args ...string) recordedCall {
	call := recordedCall{name: name, args: append([]string(nil), args...)}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	return call
}

func (f *fakeRunner) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

// decodes returns the decode calls: the ones that ask the child for audio.
func (f *fakeRunner) decodes() []recordedCall {
	var out []recordedCall
	for _, call := range f.recorded() {
		if call.name == "nice" {
			out = append(out, call)
		}
	}
	return out
}

// virtualPipe serves the span of the virtual file the decode args select: `-ss`
// skips to a sample, `-t` limits the length and `-ar` sets the sample rate.
func virtualPipe(args []string, durationSec float64, maxSamples int) (io.ReadCloser, func() error, error) {
	rate := flagValue(args, "-ar", 8000)
	total := int(math.Round(durationSec * rate))
	start := int(math.Round(flagValue(args, "-ss", 0) * rate))
	start = min(max(start, 0), total)
	end := total
	if length := flagValue(args, "-t", 0); length > 0 {
		end = min(end, start+int(math.Round(length*rate)))
	}
	if maxSamples > 0 {
		end = min(end, start+maxSamples)
	}
	end = max(end, start)
	raw := make([]byte, (end-start)*2)
	for i := start; i < end; i++ {
		binary.LittleEndian.PutUint16(raw[2*(i-start):], uint16(int16(i)))
	}
	return io.NopCloser(bytes.NewReader(raw)), func() error { return nil }, nil
}

func flagValue(args []string, flag string, def float64) float64 {
	for i := 0; i+1 < len(args); i++ {
		if args[i] != flag {
			continue
		}
		value, err := strconv.ParseFloat(args[i+1], 64)
		if err != nil {
			return def
		}
		return value
	}
	return def
}

// pcmProbeStride walks a returned span in prime steps: a span of a virtual
// file must carry sample base+i at i, and a stride that never lines up with a
// power of two catches a repeated or shifted block without comparing millions
// of samples one by one.
const pcmProbeStride = 1021

// assertPCM checks that got is samples [base, base+n) of the virtual file.
func assertPCM(t *testing.T, what string, got []int16, base, n int) {
	t.Helper()
	if len(got) != n {
		t.Fatalf("%s: got %d samples, want %d", what, len(got), n)
	}
	for i := 0; i < n; i += pcmProbeStride {
		if want := int16(base + i); got[i] != want {
			t.Fatalf("%s: sample %d = %d, want %d", what, i, got[i], want)
		}
	}
	if n > 0 {
		if want := int16(base + n - 1); got[n-1] != want {
			t.Fatalf("%s: last sample %d = %d, want %d", what, n-1, got[n-1], want)
		}
	}
}

func assertArgsContain(t *testing.T, what string, args []string, want ...string) {
	t.Helper()
	for i := 0; i+len(want) <= len(args); i++ {
		if equalArgs(args[i:i+len(want)], want) {
			return
		}
	}
	t.Fatalf("%s: args %v do not contain %v", what, args, want)
}

func equalArgs(got, want []string) bool {
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestExtractorContract_Args(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.1 the decode is nice -n 19 ffmpeg writing 8 kHz mono s16le PCM to stdout", func(t *testing.T) {
				runner := newFakeRunner(60)
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 1 {
					t.Fatalf("expected one span, got %d: %+v", len(spans), spans)
				}
				assertPCM(t, "the head span of a 60 s file", spans[0].PCM, 0, 60*8000)

				decodes := runner.decodes()
				if len(decodes) != 1 {
					t.Fatalf("expected one decode, got %d: %+v", len(decodes), decodes)
				}
				args := decodes[0].args
				if got := strings.Join(args[:3], " "); got != "-n 19 ffmpeg" {
					t.Fatalf("expected the decode to run 'nice -n 19 ffmpeg', got %q", got)
				}
				assertArgsContain(t, "decode", args, "-ar", "8000", "-ac", "1", "-f", "s16le", "-")
				if args[len(args)-1] != "-" {
					t.Fatalf("expected the PCM to go to stdout, got last arg %q", args[len(args)-1])
				}
				input := -1
				for i, arg := range args {
					if arg == "-i" && i+1 < len(args) && args[i+1] == "/media/ep.mkv" {
						input = i
					}
				}
				if input < 0 {
					t.Fatalf("expected the decode to read the episode path, got %v", args)
				}
				for _, arg := range args {
					if arg == "/media/ep.mkv" {
						continue
					}
					if strings.HasPrefix(arg, "/") {
						t.Fatalf("decode arg %q looks like an output file, want no file written", arg)
					}
				}
			})
		})
	}
}

func TestExtractorContract_FullScan(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.2 a zero window decodes the whole file once", func(t *testing.T) {
				runner := newFakeRunner(4)
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", Window{})
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 1 {
					t.Fatalf("expected one span, got %d: %+v", len(spans), spans)
				}
				if spans[0].StartSec != 0 {
					t.Fatalf("expected the span to start at 0, got %v", spans[0].StartSec)
				}
				assertPCM(t, "the full scan span", spans[0].PCM, 0, 4*8000)
				if got := len(runner.decodes()); got != 1 {
					t.Fatalf("expected the file to be decoded once, got %d decodes", got)
				}
			})
		})
	}
}

func TestExtractorContract_Overlap(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.2 overlapping head and tail spans yield one span with no repeated sample", func(t *testing.T) {
				runner := newFakeRunner(300)
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", Window{HeadSec: 480, TailSec: 240})
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 1 {
					t.Fatalf("expected the 300 s file in one span, got %d: %+v", len(spans), spans)
				}
				if spans[0].StartSec != 0 {
					t.Fatalf("expected the span to start at 0, got %v", spans[0].StartSec)
				}
				assertPCM(t, "the whole 300 s file", spans[0].PCM, 0, 300*8000)
				if got := len(runner.decodes()); got != 1 {
					t.Fatalf("expected the shared audio to be decoded once, got %d decodes", got)
				}
			})
		})
	}
}

func TestExtractorContract_NegativeWindow(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.2 a negative window side clamps to zero and never becomes a full scan", func(t *testing.T) {
				window := Window{HeadSec: -5, TailSec: 4}
				if got := (Params{Window: window}).ScanMode(); got != "headtail" {
					t.Fatalf("expected Params.ScanMode to report headtail for a negative window side, got %q", got)
				}

				runner := newFakeRunner(10)
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", window)
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 1 {
					t.Fatalf("expected the tail span only, got %d: %+v", len(spans), spans)
				}
				if spans[0].StartSec != 6 {
					t.Fatalf("expected the tail span to start at 6, got %v", spans[0].StartSec)
				}
				assertPCM(t, "the tail span of a negative-head window", spans[0].PCM, 6*8000, 4*8000)
				decodes := runner.decodes()
				if len(decodes) != 1 {
					t.Fatalf("expected one decode, got %d: %+v", len(decodes), decodes)
				}
				assertArgsContain(t, "the tail decode", decodes[0].args, "-ss", "6", "-t", "4")
			})

			t.Run("extractor.extract.2 a negative-only window decodes nothing instead of the whole file", func(t *testing.T) {
				for _, window := range []Window{{HeadSec: -5}, {TailSec: -4}, {HeadSec: -5, TailSec: -4}} {
					runner := newFakeRunner(10)
					spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", window)
					if err != nil {
						t.Fatalf("Extract(%+v): %v", window, err)
					}
					if len(spans) != 0 {
						t.Fatalf("window %+v: expected no span, got %+v", window, spans)
					}
					if got := len(runner.decodes()); got != 0 {
						t.Fatalf("window %+v: expected no decode, got %d", window, got)
					}
					if got := (Params{Window: window}).ScanMode(); got != "headtail" {
						t.Fatalf("window %+v: expected ScanMode headtail, got %q", window, got)
					}
				}
			})
		})
	}
}

func TestExtractorContract_Timestamps(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.3 the head span starts at 0 and the tail span at its absolute media time", func(t *testing.T) {
				runner := newFakeRunner(3600)
				runner.maxSpanSamples = 8000 // one second per span: the offsets are what this case proves
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", Window{HeadSec: 480, TailSec: 240})
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 2 {
					t.Fatalf("expected a head and a tail span, got %d: %+v", len(spans), spans)
				}
				if spans[0].StartSec != 0 {
					t.Fatalf("expected the head span to start at 0, got %v", spans[0].StartSec)
				}
				if spans[1].StartSec != 3360 {
					t.Fatalf("expected the tail span to start at 3360, got %v", spans[1].StartSec)
				}
				if spans[0].StartSec >= spans[1].StartSec {
					t.Fatalf("expected ascending start times, got %v then %v", spans[0].StartSec, spans[1].StartSec)
				}
				assertPCM(t, "the head span", spans[0].PCM, 0, 8000)
				assertPCM(t, "the tail span", spans[1].PCM, 3360*8000, 8000)

				decodes := runner.decodes()
				if len(decodes) != 2 {
					t.Fatalf("expected a head and a tail decode, got %d", len(decodes))
				}
				assertArgsContain(t, "the head decode", decodes[0].args, "-t", "480")
				assertArgsContain(t, "the tail decode", decodes[1].args, "-ss", "3360", "-t", "240")
			})

			t.Run("extractor.extract.3 a head-only window yields one span at 0 and a tail-only window one at duration-TailSec", func(t *testing.T) {
				headRunner := newFakeRunner(60)
				headSpans, err := impl.new(DefaultParams(), headRunner).Extract(context.Background(), "/media/ep.mkv", Window{HeadSec: 8})
				if err != nil {
					t.Fatalf("Extract head only: %v", err)
				}
				if len(headSpans) != 1 || headSpans[0].StartSec != 0 {
					t.Fatalf("expected one span at 0, got %+v", headSpans)
				}
				assertPCM(t, "the head-only span", headSpans[0].PCM, 0, 8*8000)

				tailRunner := newFakeRunner(60)
				tailSpans, err := impl.new(DefaultParams(), tailRunner).Extract(context.Background(), "/media/ep.mkv", Window{TailSec: 4})
				if err != nil {
					t.Fatalf("Extract tail only: %v", err)
				}
				if len(tailSpans) != 1 || tailSpans[0].StartSec != 56 {
					t.Fatalf("expected one span at 56, got %+v", tailSpans)
				}
				assertPCM(t, "the tail-only span", tailSpans[0].PCM, 56*8000, 4*8000)
			})
		})
	}
}

func TestExtractorContract_SampleRate(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.1 the sample rate and nice level come from Params", func(t *testing.T) {
				p := DefaultParams()
				p.SampleRate = 16000
				p.NiceLevel = 5
				runner := newFakeRunner(10)
				if _, err := impl.new(p, runner).Extract(context.Background(), "/media/ep.mkv", Window{}); err != nil {
					t.Fatalf("Extract: %v", err)
				}
				decodes := runner.decodes()
				if len(decodes) != 1 {
					t.Fatalf("expected one decode, got %d: %+v", len(decodes), decodes)
				}
				args := decodes[0].args
				if got := strings.Join(args[:3], " "); got != "-n 5 ffmpeg" {
					t.Fatalf("expected 'nice -n 5 ffmpeg', got %q", got)
				}
				assertArgsContain(t, "decode", args, "-ar", "16000", "-ac", "1", "-f", "s16le", "-")
			})
		})
	}
}

// blockingReader blocks until the context is cancelled, standing in for a
// decoder that would otherwise stream for minutes.
type blockingReader struct {
	ctx     context.Context
	entered chan struct{}
	once    sync.Once
}

func (b *blockingReader) Read([]byte) (int, error) {
	b.once.Do(func() { close(b.entered) })
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *blockingReader) Close() error { return nil }

func TestExtractorContract_Cancel(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.4 commandrunner.pipe.1 a cancelled context stops the decode and returns the context's error", func(t *testing.T) {
				runner := newFakeRunner(60)
				entered := make(chan struct{})
				waited := make(chan struct{})
				runner.pipe = func(ctx context.Context, _ recordedCall) (io.ReadCloser, func() error, error) {
					wait := func() error {
						close(waited)
						return nil
					}
					return &blockingReader{ctx: ctx, entered: entered}, wait, nil
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				ext := impl.new(DefaultParams(), runner)

				type result struct {
					spans []AudioSpan
					err   error
				}
				done := make(chan result, 1)
				go func() {
					spans, err := ext.Extract(ctx, "/media/ep.mkv", Window{})
					done <- result{spans: spans, err: err}
				}()

				select {
				case <-entered:
				case <-time.After(10 * time.Second):
					t.Fatal("the decode never started reading")
				}
				cancel()

				select {
				case got := <-done:
					if !errors.Is(got.err, context.Canceled) {
						t.Fatalf("expected an error wrapping context.Canceled, got %v", got.err)
					}
					if len(got.spans) != 0 {
						t.Fatalf("expected no spans, got %+v", got.spans)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("Extract did not return after the context was cancelled")
				}
				select {
				case <-waited:
				default:
					t.Fatal("expected the cancelled child to be reaped")
				}
			})
		})
	}
}

func TestExtractorContract_Failures(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.6 a failed duration probe returns an error and no spans", func(t *testing.T) {
				runner := newFakeRunner(60)
				runner.probeErr = errors.New("ffprobe: No such file or directory")
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err == nil {
					t.Fatal("expected an error from the failed probe")
				}
				if !strings.Contains(err.Error(), "No such file or directory") {
					t.Fatalf("expected the probe error to be carried, got %v", err)
				}
				if len(spans) != 0 {
					t.Fatalf("expected no spans, got %+v", spans)
				}
				if got := len(runner.decodes()); got != 0 {
					t.Fatalf("expected no decode after a failed probe, got %d", got)
				}
			})

			t.Run("extractor.extract.6 a decode that cannot start returns an error and no spans", func(t *testing.T) {
				runner := newFakeRunner(60)
				runner.pipe = func(context.Context, recordedCall) (io.ReadCloser, func() error, error) {
					return nil, nil, errors.New("nice: exec: \"nice\": executable file not found in $PATH")
				}
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err == nil {
					t.Fatal("expected an error from the failed decode")
				}
				if len(spans) != 0 {
					t.Fatalf("expected no spans, got %+v", spans)
				}
			})

			t.Run("extractor.extract.6 an unparsable duration probe output returns an error and no spans", func(t *testing.T) {
				runner := newFakeRunner(60)
				runner.probeOut = "N/A"
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err == nil {
					t.Fatal("expected an error from the unparsable probe output")
				}
				if len(spans) != 0 {
					t.Fatalf("expected no spans, got %+v", spans)
				}
				if got := len(runner.decodes()); got != 0 {
					t.Fatalf("expected no decode after an unparsable probe, got %d", got)
				}
			})

			t.Run("extractor.extract.6 a decode exiting non-zero returns an error carrying its stderr and no spans", func(t *testing.T) {
				runner := newFakeRunner(60)
				runner.pipe = func(context.Context, recordedCall) (io.ReadCloser, func() error, error) {
					stdout := io.NopCloser(bytes.NewReader(make([]byte, 8)))
					wait := func() error {
						return errors.New("series: nice -n 19 ffmpeg -i /media/ep.mkv: exit status 1: /media/ep.mkv: Invalid data found")
					}
					return stdout, wait, nil
				}
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err == nil {
					t.Fatal("expected an error from the non-zero exit")
				}
				if !strings.Contains(err.Error(), "Invalid data found") {
					t.Fatalf("expected the drained stderr to be carried, got %v", err)
				}
				if len(spans) != 0 {
					t.Fatalf("expected no spans, got %+v", spans)
				}
			})

			t.Run("extractor.extract.6 a stream cut short by a read error returns an error and no partial span", func(t *testing.T) {
				runner := newFakeRunner(60)
				runner.pipe = func(context.Context, recordedCall) (io.ReadCloser, func() error, error) {
					reader := io.MultiReader(bytes.NewReader(make([]byte, 8)), failingReader{})
					return io.NopCloser(reader), func() error { return nil }, nil
				}
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err == nil {
					t.Fatal("expected an error from the read failure")
				}
				if len(spans) != 0 {
					t.Fatalf("expected no partial span, got %+v", spans)
				}
			})
		})
	}
}

// failingReader fails every read, standing in for a decoder that dies mid
// stream.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("read from killed ffmpeg: bad file descriptor")
}

func TestExtractorContract_HalfSample(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.5 a trailing half sample is dropped", func(t *testing.T) {
				runner := newFakeRunner(4)
				runner.pipe = func(context.Context, recordedCall) (io.ReadCloser, func() error, error) {
					stream := []byte{0x01, 0x00, 0x02, 0x00, 0x03, 0x00, 0x7f}
					return io.NopCloser(bytes.NewReader(stream)), func() error { return nil }, nil
				}
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", Window{})
				if err != nil {
					t.Fatalf("Extract: %v", err)
				}
				if len(spans) != 1 {
					t.Fatalf("expected one span, got %d: %+v", len(spans), spans)
				}
				if got, want := spans[0].PCM, []int16{1, 2, 3}; !slices.Equal(got, want) {
					t.Fatalf("expected %v, got %v", want, got)
				}
			})
		})
	}
}

func TestExtractorContract_ZeroDuration(t *testing.T) {
	t.Parallel()
	for _, impl := range extractorImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("extractor.extract.3 a zero duration file yields no spans and no error", func(t *testing.T) {
				runner := newFakeRunner(0)
				spans, err := impl.new(DefaultParams(), runner).Extract(context.Background(), "/media/ep.mkv", DefaultParams().Window)
				if err != nil {
					t.Fatalf("expected no error for a zero duration file, got %v", err)
				}
				if len(spans) != 0 {
					t.Fatalf("expected no spans, got %+v", spans)
				}
				if got := len(runner.decodes()); got != 0 {
					t.Fatalf("expected no decode of a zero duration file, got %d", got)
				}
			})
		})
	}
}
