package series

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
)

// AudioSpan is one decoded span of a media file: 8 kHz mono 16-bit PCM and the
// absolute media time of its first sample. (S6)
type AudioSpan struct {
	StartSec float64 `json:"startSec"`
	PCM      []int16 `json:"-"`
}

// CommandRunner executes the external decoders the series paths use.
type CommandRunner interface {
	// Output runs the command to completion and returns its stdout.
	//  (commandrunner.output.1) A non-zero exit returns an error carrying the
	//  command's drained stderr. (S6)
	Output(ctx context.Context, name string, args ...string) ([]byte, error)

	// Pipe starts the command and returns its stdout stream and a wait func
	// that reaps it and reports its exit.
	//  (commandrunner.pipe.1) The runner drains the child's stderr, so a child
	//  writing any amount of stderr never blocks the stream, and cancelling ctx
	//  kills the child. (S6)
	Pipe(ctx context.Context, name string, args ...string) (stdout io.ReadCloser, wait func() error, err error)
}

// Extractor decodes the audio of one media file to 8 kHz mono PCM. (S6)
type Extractor interface {
	// Extract decodes the spans of path that window selects and returns them
	// in ascending start time.
	//  (extractor.extract.1) The decode command is `nice -n <NiceLevel>
	//  ffmpeg`, reading path and writing `-ar <SampleRate> -ac 1 -f s16le` PCM
	//  to stdout; no output file is written. (S6)
	//  (extractor.extract.2) A zero Window decodes the whole file once; a
	//  non-zero Window decodes the first HeadSec seconds and the last TailSec
	//  seconds, and where the two spans overlap the shared audio is decoded
	//  once, so no returned sample appears twice. (S6)
	//  (extractor.extract.3) Every span's StartSec is the absolute media time
	//  of its first sample: 0 for the head span and duration-TailSec (shifted
	//  by the deduplicated overlap) for the tail span. (S6)
	//  (extractor.extract.4) Cancelling ctx stops the decode, kills the child
	//  and returns an error wrapping ctx's error. (S6)
	//  (extractor.extract.5) A trailing half sample from a stream cut short is
	//  dropped, so every returned span holds whole 16-bit samples. (S6)
	//  (extractor.extract.6) A decode or duration-probe failure returns an
	//  error and no spans. (S6)
	Extract(ctx context.Context, path string, window Window) ([]AudioSpan, error)
}

// ExtractorOption configures NewExtractor.
type ExtractorOption func(*extractor)

// WithRunner replaces the command runner (tests).
//
//	(withrunner.1) A head/tail and a full decode both go through the given
//	runner and no child process is spawned. (S6)
func WithRunner(r CommandRunner) ExtractorOption {
	return func(e *extractor) {
		e.runner = r
	}
}

// NewExtractor returns an Extractor that decodes with p's sample rate and nice
// level; with no option it uses the real command runner.
//
//	(newextractor.1)
func NewExtractor(p Params, opts ...ExtractorOption) Extractor {
	e := &extractor{params: p, runner: defaultRunner{}}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	if e.runner == nil {
		e.runner = defaultRunner{}
	}
	return e
}

// extractor decodes with params through runner. It holds no state between
// calls, so one extractor serves concurrent episodes. (R2)
type extractor struct {
	params Params
	runner CommandRunner
}

// Extract probes the duration, plans the spans the window selects and decodes
// each of them exactly once.
func (e *extractor) Extract(ctx context.Context, path string, window Window) ([]AudioSpan, error) {
	duration, err := e.duration(ctx, path)
	if err != nil {
		return nil, err
	}
	if duration <= 0 {
		return nil, nil
	}
	plans := spanPlans(window, duration)
	spans := make([]AudioSpan, 0, len(plans))
	for _, plan := range plans {
		span, err := e.decode(ctx, path, plan)
		if err != nil {
			return nil, err
		}
		spans = append(spans, span)
	}
	return spans, nil
}

// duration asks ffprobe for the media duration in seconds.
//
//	(extractor.extract.6)
func (e *extractor) duration(ctx context.Context, path string) (float64, error) {
	args := []string{
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1",
		path,
	}
	out, err := e.runner.Output(ctx, "ffprobe", args...)
	if err != nil {
		return 0, fmt.Errorf("series: probe duration of %q: %w", path, err)
	}
	text := strings.TrimSpace(string(out))
	seconds, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return 0, fmt.Errorf("series: probe duration of %q: parse %q: %w", path, text, err)
	}
	return seconds, nil
}

// decode runs one planned span through the decoder and reads its PCM.
func (e *extractor) decode(ctx context.Context, path string, plan spanPlan) (AudioSpan, error) {
	stdout, wait, err := e.runner.Pipe(ctx, "nice", e.decodeArgs(path, plan)...)
	if err != nil {
		return AudioSpan{}, fmt.Errorf("series: decode %q: %w", path, err)
	}
	raw, readErr := io.ReadAll(stdout)
	closeErr := stdout.Close()
	waitErr := wait()
	if err := decodeFailure(ctx, readErr, closeErr, waitErr); err != nil {
		return AudioSpan{}, fmt.Errorf("series: decode %q: %w", path, err)
	}
	return AudioSpan{StartSec: plan.startSec, PCM: pcmSamples(raw)}, nil
}

// decodeFailure reports why a finished decode produced no usable span: a
// cancelled context first, so the caller sees the context's error. (S6)
func decodeFailure(ctx context.Context, readErr, closeErr, waitErr error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, err := range []error{readErr, closeErr, waitErr} {
		if err != nil {
			return err
		}
	}
	return nil
}

// decodeArgs builds the `nice -n <NiceLevel> ffmpeg` argv of one span.
//
//	(extractor.extract.1)
func (e *extractor) decodeArgs(path string, plan spanPlan) []string {
	args := []string{
		"-n", strconv.Itoa(e.params.NiceLevel),
		"ffmpeg",
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
	}
	if plan.startSec > 0 {
		args = append(args, "-ss", formatSeconds(plan.startSec))
	}
	if plan.lengthSec > 0 {
		args = append(args, "-t", formatSeconds(plan.lengthSec))
	}
	return append(args,
		"-i", path,
		"-vn",
		"-ar", strconv.Itoa(e.params.SampleRate),
		"-ac", "1",
		"-f", "s16le",
		"-",
	)
}

// pcmSamples reads little-endian s16le bytes, dropping a trailing half sample.
//
//	(extractor.extract.5)
func pcmSamples(raw []byte) []int16 {
	samples := make([]int16, len(raw)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(raw[2*i:]))
	}
	return samples
}

// spanPlan is one decode: startSec into the media and the length to read, 0
// meaning to the end of the file.
type spanPlan struct {
	startSec  float64
	lengthSec float64
}

// spanPlans returns the decodes window selects over a file of duration
// seconds, in ascending start time. Only a window whose sides are both zero
// decodes the whole file, the rule Params.ScanMode uses; a negative side
// clamps to zero seconds of audio on that side instead of widening to a full
// scan. The tail starts after the head ends, so the audio the two share is
// decoded once and no sample repeats. (S6, extractor.extract.2)
func spanPlans(window Window, duration float64) []spanPlan {
	if window.HeadSec == 0 && window.TailSec == 0 {
		return []spanPlan{{}}
	}
	headEnd := math.Min(math.Max(window.HeadSec, 0), duration)
	plans := make([]spanPlan, 0, 2)
	if headEnd > 0 {
		plans = append(plans, spanPlan{startSec: 0, lengthSec: headEnd})
	}
	tailSec := math.Max(window.TailSec, 0)
	if tailSec <= 0 {
		return plans
	}
	tailStart := math.Max(duration-tailSec, headEnd)
	if tailStart < duration {
		plans = append(plans, spanPlan{startSec: tailStart, lengthSec: duration - tailStart})
	}
	return plans
}

func formatSeconds(seconds float64) string {
	return strconv.FormatFloat(seconds, 'f', -1, 64)
}

// defaultRunner runs the real decoders as child processes.
type defaultRunner struct{}

// Output runs name to completion and keeps the child's stderr for the error.
//
//	(commandrunner.output.1)
func (defaultRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, commandFailure(name, args, err, stderr.String())
	}
	return out, nil
}

// Pipe starts name, streams its stdout and drains stderr on a goroutine that
// os/exec owns, so a child writing any amount of stderr never blocks.
//
//	(commandrunner.pipe.1)
func (defaultRunner) Pipe(ctx context.Context, name string, args ...string) (io.ReadCloser, func() error, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil, fmt.Errorf("series: pipe stdout of %s: %w", name, err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, nil, commandFailure(name, args, err, "")
	}
	wait := func() error {
		if err := cmd.Wait(); err != nil {
			return commandFailure(name, args, err, stderr.String())
		}
		return nil
	}
	return stdout, wait, nil
}

// commandFailure names the command and carries its drained stderr. (S6)
func commandFailure(name string, args []string, err error, stderr string) error {
	command := strings.TrimSpace(name + " " + strings.Join(args, " "))
	if text := strings.TrimSpace(stderr); text != "" {
		return fmt.Errorf("series: %s: %w: %s", command, err, text)
	}
	return fmt.Errorf("series: %s: %w", command, err)
}
