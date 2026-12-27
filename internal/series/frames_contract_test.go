package series

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// frameRendererImpl is one implementation of the frame renderer contract.
// Every contract test runs against each implementation, including fakes.
type frameRendererImpl struct {
	name string
	new  func(CommandRunner, Params) (FrameRenderer, error)
}

func frameRendererImplementations() []frameRendererImpl {
	return []frameRendererImpl{
		{name: "NewFrameRenderer", new: NewFrameRenderer},
	}
}

// frameRunner stands in for ffmpeg. By default it answers every render with a
// real JPEG whose width is the scale arg it was asked for and whose colour
// encodes the seek time, so a returned still identifies the request that
// produced it.
type frameRunner struct {
	mu     sync.Mutex
	calls  []recordedCall
	output func(ctx context.Context, call recordedCall) ([]byte, error)
}

func newFrameRunner(t *testing.T) *frameRunner {
	t.Helper()
	return &frameRunner{output: func(_ context.Context, call recordedCall) ([]byte, error) {
		return testFrameJPEG(t, scaleArg(call.args), seekArg(call.args)), nil
	}}
}

func (f *frameRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	call := f.record(name, args...)
	return f.output(ctx, call)
}

func (f *frameRunner) Pipe(ctx context.Context, name string, args ...string) (io.ReadCloser, func() error, error) {
	raw, err := f.Output(ctx, name, args...)
	if err != nil {
		return nil, nil, err
	}
	return io.NopCloser(bytes.NewReader(raw)), func() error { return nil }, nil
}

func (f *frameRunner) record(name string, args ...string) recordedCall {
	call := recordedCall{name: name, args: append([]string(nil), args...)}
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
	return call
}

func (f *frameRunner) recorded() []recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recordedCall(nil), f.calls...)
}

// scaleArg reads the width the args ask ffmpeg to scale to.
func scaleArg(args []string) int {
	for _, arg := range args {
		head, ok := strings.CutPrefix(arg, "scale=")
		if !ok {
			continue
		}
		width, _, _ := strings.Cut(head, ":")
		if n, err := strconv.Atoi(width); err == nil && n > 0 {
			return n
		}
	}
	return DefaultParams().FrameWidth
}

// seekArg reads the time the args seek to.
func seekArg(args []string) float64 {
	return flagValue(args, "-ss", 0)
}

// testFrameJPEG renders a real JPEG of width pixels whose colour is the seek
// time, so two different requests never share bytes.
func testFrameJPEG(t *testing.T, width int, shade float64) []byte {
	t.Helper()
	if width <= 0 {
		width = DefaultParams().FrameWidth
	}
	level := uint8(math.Mod(math.Abs(shade)*3+17, 251))
	img := image.NewRGBA(image.Rect(0, 0, width, 2))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{R: level, G: level / 2, B: 255 - level, A: 255}), image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("encode a %d px test JPEG: %v", width, err)
	}
	return buf.Bytes()
}

func mustFrameRenderer(t *testing.T, impl frameRendererImpl, runner CommandRunner, p Params) FrameRenderer {
	t.Helper()
	renderer, err := impl.new(runner, p)
	if err != nil {
		t.Fatalf("NewFrameRenderer: %v", err)
	}
	return renderer
}

func TestFrameRendererContract_Order(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.2 four requests come back in request order with their ItemID and AtSec", func(t *testing.T) {
				// The requests are out of order by item id and by time, so a
				// renderer that sorted either way would answer the wrong frame.
				requests := []FrameRequest{
					{ItemID: "ep-d", Path: "/media/d.mkv", AtSec: 40.25},
					{ItemID: "ep-a", Path: "/media/a.mkv", AtSec: 10.5},
					{ItemID: "ep-c", Path: "/media/c.mkv", AtSec: 30},
					{ItemID: "ep-b", Path: "/media/b.mkv", AtSec: 20.75},
				}
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())

				stills, err := renderer.Render(context.Background(), requests)
				if err != nil {
					t.Fatalf("Render: %v", err)
				}
				if len(stills) != len(requests) {
					t.Fatalf("expected %d stills, got %d: %+v", len(requests), len(stills), stills)
				}
				for i, request := range requests {
					if stills[i].ItemID != request.ItemID || stills[i].AtSec != request.AtSec {
						t.Fatalf("still %d carries %s at %v s, want %s at %v s",
							i, stills[i].ItemID, stills[i].AtSec, request.ItemID, request.AtSec)
					}
					if want := testFrameJPEG(t, DefaultParams().FrameWidth, request.AtSec); !bytes.Equal(stills[i].JPEG, want) {
						t.Fatalf("still %d does not carry the frame rendered for its own request", i)
					}
				}
				if got := len(runner.recorded()); got != len(requests) {
					t.Fatalf("expected one render per request, got %d calls", got)
				}
			})

			t.Run("framerenderer.render.2 zero requests render nothing and call nothing", func(t *testing.T) {
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())

				stills, err := renderer.Render(context.Background(), nil)
				if err != nil {
					t.Fatalf("Render of no requests: %v", err)
				}
				if len(stills) != 0 {
					t.Fatalf("expected no stills, got %+v", stills)
				}
				if got := len(runner.recorded()); got != 0 {
					t.Fatalf("expected no render for no request, got %d calls", got)
				}
			})
		})
	}
}

func TestFrameRendererContract_Width(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.1 the scale arg follows FrameWidth: 480 then 240", func(t *testing.T) {
				for _, width := range []int{480, 240} {
					p := DefaultParams()
					p.FrameWidth = width
					runner := newFrameRunner(t)
					renderer := mustFrameRenderer(t, impl, runner, p)

					stills, err := renderer.Render(context.Background(), []FrameRequest{
						{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 12},
					})
					if err != nil {
						t.Fatalf("Render at FrameWidth %d: %v", width, err)
					}
					if len(stills) != 1 {
						t.Fatalf("Render at FrameWidth %d: expected one still, got %d", width, len(stills))
					}
					calls := runner.recorded()
					if len(calls) != 1 {
						t.Fatalf("Render at FrameWidth %d: expected one call, got %d", width, len(calls))
					}
					scale := "scale=" + strconv.Itoa(width) + ":-1"
					if !slices.Contains(calls[0].args, scale) {
						t.Fatalf("expected the args to carry %q, got %v", scale, calls[0].args)
					}
					config, err := jpeg.DecodeConfig(bytes.NewReader(stills[0].JPEG))
					if err != nil {
						t.Fatalf("Render at FrameWidth %d: the still is not a JPEG: %v", width, err)
					}
					if config.Width != width {
						t.Fatalf("expected a %d px wide still, got %d px", width, config.Width)
					}
				}
			})
		})
	}
}

// TestFrameRendererContract_NoFiles changes the working directory, so it runs
// without t.Parallel.
func TestFrameRendererContract_NoFiles(t *testing.T) {
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.1 a render in a temp working directory leaves it empty and carries no output path", func(t *testing.T) {
				dir := t.TempDir()
				t.Chdir(dir)
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())

				stills, err := renderer.Render(context.Background(), []FrameRequest{
					{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 12},
					{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 14},
				})
				if err != nil {
					t.Fatalf("Render: %v", err)
				}
				if len(stills) != 2 {
					t.Fatalf("expected two stills, got %d", len(stills))
				}
				if names := dirEntryNames(t, dir); len(names) != 0 {
					t.Fatalf("expected the working directory to stay empty, found %v", names)
				}
				calls := runner.recorded()
				if len(calls) != 2 {
					t.Fatalf("expected two renders, got %d", len(calls))
				}
				for _, call := range calls {
					assertNoOutputPath(t, call.args)
				}
			})
		})
	}
}

// assertNoOutputPath refuses any arg that names a file the renderer could have
// written: the episode path it reads and stdout `-` are the only ones allowed.
//
//	(framerenderer.render.1)
func assertNoOutputPath(t *testing.T, args []string) {
	t.Helper()
	for _, arg := range args {
		if arg == "/media/ep.mkv" || arg == "-" {
			continue
		}
		if strings.ContainsAny(arg, `/\`) {
			t.Fatalf("arg %q looks like a file path; no output path belongs in the args: %v", arg, args)
		}
		for _, ext := range []string{".jpg", ".jpeg", ".png", ".tmp"} {
			if strings.HasSuffix(strings.ToLower(arg), ext) {
				t.Fatalf("arg %q names an output file: %v", arg, args)
			}
		}
	}
}

func TestFrameRendererContract_TooMany(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.3 seven requests with a limit of six are refused and render nothing", func(t *testing.T) {
				p := DefaultParams()
				if p.MaxFramesPerRender != 6 {
					t.Fatalf("expected the default MaxFramesPerRender to be 6, got %d", p.MaxFramesPerRender)
				}
				requests := make([]FrameRequest, 0, 7)
				for i := range 7 {
					requests = append(requests, FrameRequest{
						ItemID: "ep1", Path: "/media/ep.mkv", AtSec: float64(i) * 10,
					})
				}
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, p)

				stills, err := renderer.Render(context.Background(), requests)
				if err == nil {
					t.Fatalf("expected an error for 7 requests over a limit of 6, got %d stills", len(stills))
				}
				if !strings.Contains(err.Error(), "limit") || !strings.Contains(err.Error(), strconv.Itoa(p.MaxFramesPerRender)) {
					t.Fatalf("expected the error to name the limit of %d, got %v", p.MaxFramesPerRender, err)
				}
				if stills != nil {
					t.Fatalf("expected nil frames, got %d", len(stills))
				}
				if got := len(runner.recorded()); got != 0 {
					t.Fatalf("expected no render at all, not the first six: %d calls", got)
				}
			})
		})
	}
}

func TestFrameRendererContract_PartialFailure(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.4 a failing third of four renders returns an error and no frames", func(t *testing.T) {
				runner := newFrameRunner(t)
				failing := 0
				runner.output = func(_ context.Context, call recordedCall) ([]byte, error) {
					failing++
					if failing == 3 {
						return nil, errors.New("series: ffmpeg -i /media/c.mkv: exit status 1: Invalid data found")
					}
					return testFrameJPEG(t, scaleArg(call.args), seekArg(call.args)), nil
				}
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				requests := []FrameRequest{
					{ItemID: "ep1", Path: "/media/a.mkv", AtSec: 12},
					{ItemID: "ep1", Path: "/media/b.mkv", AtSec: 14},
					{ItemID: "ep1", Path: "/media/c.mkv", AtSec: 16},
					{ItemID: "ep1", Path: "/media/d.mkv", AtSec: 18},
				}

				stills, err := renderer.Render(context.Background(), requests)
				if err == nil {
					t.Fatalf("expected an error from the failed render, got %d stills", len(stills))
				}
				if !strings.Contains(err.Error(), "Invalid data found") {
					t.Fatalf("expected the render failure to be carried, got %v", err)
				}
				if stills != nil {
					t.Fatalf("expected nil frames and no partial result, got %d", len(stills))
				}
			})

			t.Run("framerenderer.render.4 a context cancelled mid-render returns the context's error and no frames", func(t *testing.T) {
				runner := newFrameRunner(t)
				entered := make(chan struct{})
				killed := make(chan struct{})
				var once sync.Once
				runner.output = func(ctx context.Context, _ recordedCall) ([]byte, error) {
					once.Do(func() { close(entered) })
					<-ctx.Done()
					close(killed)
					return nil, ctx.Err()
				}
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()

				type result struct {
					stills []Still
					err    error
				}
				done := make(chan result, 1)
				go func() {
					stills, err := renderer.Render(ctx, []FrameRequest{
						{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 12},
					})
					done <- result{stills: stills, err: err}
				}()

				select {
				case <-entered:
				case <-time.After(10 * time.Second):
					t.Fatal("the render never started")
				}
				cancel()

				select {
				case got := <-done:
					if !errors.Is(got.err, context.Canceled) {
						t.Fatalf("expected an error wrapping context.Canceled, got %v", got.err)
					}
					if got.stills != nil {
						t.Fatalf("expected nil frames, got %d", len(got.stills))
					}
				case <-time.After(10 * time.Second):
					t.Fatal("Render did not return after the context was cancelled")
				}
				select {
				case <-killed:
				default:
					t.Fatal("expected the cancelled render's child to be killed")
				}
			})

			t.Run("framerenderer.render.4 an already cancelled context renders nothing", func(t *testing.T) {
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				ctx, cancel := context.WithCancel(context.Background())
				cancel()

				stills, err := renderer.Render(ctx, []FrameRequest{
					{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 12},
				})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("expected an error wrapping context.Canceled, got %v", err)
				}
				if stills != nil {
					t.Fatalf("expected nil frames, got %d", len(stills))
				}
			})
		})
	}
}

func TestFrameRendererContract_SeekArgs(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.5 the args seek to 230.5 s before the input", func(t *testing.T) {
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())

				stills, err := renderer.Render(context.Background(), []FrameRequest{
					{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 230.5},
				})
				if err != nil {
					t.Fatalf("Render: %v", err)
				}
				if len(stills) != 1 {
					t.Fatalf("expected one still, got %d", len(stills))
				}
				calls := runner.recorded()
				if len(calls) != 1 {
					t.Fatalf("expected one render, got %d", len(calls))
				}
				if calls[0].name != "ffmpeg" {
					t.Fatalf("expected the render to run ffmpeg, got %q", calls[0].name)
				}
				args := calls[0].args
				seek := slices.Index(args, "-ss")
				if seek < 0 || seek+1 >= len(args) {
					t.Fatalf("expected the args to seek with -ss, got %v", args)
				}
				if args[seek+1] != "230.5" {
					t.Fatalf("expected the seek to 230.5 s, got %q in %v", args[seek+1], args)
				}
				input := slices.Index(args, "-i")
				if input < 0 || input+1 >= len(args) {
					t.Fatalf("expected the args to read the episode with -i, got %v", args)
				}
				if args[input+1] != "/media/ep.mkv" {
					t.Fatalf("expected the input to be the episode path, got %q", args[input+1])
				}
				if seek > input {
					t.Fatalf("expected the seek before the input so ffmpeg seeks and does not decode from the first frame, got %v", args)
				}
			})
		})
	}
}

func TestFrameRendererContract_JPEGMagic(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.1 a real JPEG comes back as a decodeable image/jpeg", func(t *testing.T) {
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())

				stills, err := renderer.Render(context.Background(), []FrameRequest{
					{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 12},
				})
				if err != nil {
					t.Fatalf("Render: %v", err)
				}
				if len(stills) != 1 {
					t.Fatalf("expected one still, got %d", len(stills))
				}
				if _, format, err := image.Decode(bytes.NewReader(stills[0].JPEG)); err != nil || format != "jpeg" {
					t.Fatalf("expected the still to decode as image/jpeg, got format %q err %v", format, err)
				}
			})

			t.Run("framerenderer.render.1 bytes that are not a JPEG fail naming the request and return no frames", func(t *testing.T) {
				runner := newFrameRunner(t)
				runner.output = func(context.Context, recordedCall) ([]byte, error) {
					return []byte("<html>502 Bad Gateway</html>"), nil
				}
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				request := FrameRequest{ItemID: "ep-7", Path: "/media/ep.mkv", AtSec: 230.5}

				stills, err := renderer.Render(context.Background(), []FrameRequest{request})
				if err == nil {
					t.Fatalf("expected an error for bytes that are not a JPEG, got %d stills", len(stills))
				}
				if !strings.Contains(err.Error(), request.ItemID) || !strings.Contains(err.Error(), "230.5") {
					t.Fatalf("expected the error to name the request %s at 230.5 s, got %v", request.ItemID, err)
				}
				if stills != nil {
					t.Fatalf("expected nil frames, got %d", len(stills))
				}
			})

			t.Run("framerenderer.render.1 a JPEG of the wrong width fails naming the request and returns no frames", func(t *testing.T) {
				runner := newFrameRunner(t)
				runner.output = func(_ context.Context, call recordedCall) ([]byte, error) {
					return testFrameJPEG(t, 320, seekArg(call.args)), nil
				}
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				request := FrameRequest{ItemID: "ep-7", Path: "/media/ep.mkv", AtSec: 12}

				stills, err := renderer.Render(context.Background(), []FrameRequest{request})
				if err == nil {
					t.Fatalf("expected an error for a 320 px still at FrameWidth 480, got %d stills", len(stills))
				}
				if !strings.Contains(err.Error(), request.ItemID) {
					t.Fatalf("expected the error to name the request %s, got %v", request.ItemID, err)
				}
				if stills != nil {
					t.Fatalf("expected nil frames, got %d", len(stills))
				}
			})
		})
	}
}

func TestFrameRendererContract_Deterministic(t *testing.T) {
	t.Parallel()
	for _, impl := range frameRendererImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("framerenderer.render.6 the same request rendered twice returns byte-identical frames", func(t *testing.T) {
				runner := newFrameRunner(t)
				renderer := mustFrameRenderer(t, impl, runner, DefaultParams())
				requests := []FrameRequest{{ItemID: "ep1", Path: "/media/ep.mkv", AtSec: 90.5}}

				first, err := renderer.Render(context.Background(), requests)
				if err != nil {
					t.Fatalf("first Render: %v", err)
				}
				second, err := renderer.Render(context.Background(), requests)
				if err != nil {
					t.Fatalf("second Render: %v", err)
				}
				if len(first) != 1 || len(second) != 1 {
					t.Fatalf("expected one still per render, got %d then %d", len(first), len(second))
				}
				if !bytes.Equal(first[0].JPEG, second[0].JPEG) {
					t.Fatal("the same request returned different bytes; a timestamp or a nonce is in the still")
				}
				calls := runner.recorded()
				if len(calls) != 2 {
					t.Fatalf("expected two renders, got %d", len(calls))
				}
				if !slices.Equal(calls[0].args, calls[1].args) {
					t.Fatalf("the same request produced different args:\nfirst  %v\nsecond %v", calls[0].args, calls[1].args)
				}
				if calls[0].name != "ffmpeg" {
					t.Fatalf("expected the local ffmpeg child, got %q", calls[0].name)
				}
				for _, arg := range calls[0].args {
					if strings.Contains(arg, "://") {
						t.Fatalf("the args name a network endpoint %q; rendering is local", arg)
					}
				}
			})
		})
	}
}
