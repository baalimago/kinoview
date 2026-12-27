package series

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Frame is one fingerprint frame: the absolute start time of its window, its
// RMS and, for a non-silent frame, its unit 16-band vector. (S2)
type Frame struct {
	AtSec  float64   `json:"atSec"`
	RMS    float64   `json:"rms"`
	Silent bool      `json:"silent,omitempty"`
	Vector []float32 `json:"vector,omitempty"` // Bands entries, unit length; nil when Silent
}

// Fingerprint is one episode's frame timeline plus the file identity it was
// made from. (S2)
type Fingerprint struct {
	ItemID  string    `json:"itemId"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Version int       `json:"version"`
	Window  Window    `json:"window"`
	Frames  []Frame   `json:"frames"`
}

// Fingerprinter turns an episode into its frame timeline. (S2)
type Fingerprinter interface {
	// Ensure returns the fingerprint of ep.
	//  (fingerprinter.ensure.1) Frames start at t=0 and every HopSec while
	//  t+FrameWindowSec is inside the decoded audio. A window whose RMS is
	//  below MinRMS yields a Silent frame with a nil vector; any other window
	//  yields Bands log-spaced band energies over 40-4000 Hz of a Hann window,
	//  mean-centred and scaled to a unit vector. (S2)
	//  (fingerprinter.ensure.2) A frame's AtSec is the absolute media time of
	//  its window start, including frames of a tail span. (S2, S6)
	//  (fingerprinter.ensure.3) A cached fingerprint whose Version, ItemID,
	//  Size, ModTime and Window all equal the request is returned without a
	//  decode: the Extractor is not called. (S2)
	//  (fingerprinter.ensure.4) On a miss the episode is decoded once and the
	//  fingerprint is written to <cacheDir>/series/fingerprints/<itemId>.json
	//  through a temporary file and a rename, so a reader never sees a partial
	//  file. (S2)
	//  (fingerprinter.ensure.5) When the decode fails, the previously cached
	//  file is left byte-identical and the error is returned. (S2)
	//  (fingerprinter.ensure.6) Two calls for one episode file return identical
	//  frames: no wall-clock time, no map order and no randomness enters them.
	//  (R2)
	//  (fingerprinter.ensure.7) The returned fingerprint carries the request's
	//  Version, ItemID, Size, ModTime and Window. (S2)
	Ensure(ctx context.Context, ep Episode) (Fingerprint, error)
}

// NewFingerprinter returns a Fingerprinter that decodes with ext and caches
// under cacheDir; params supply the version, window, hop, bands, min RMS and
// sample rate.
//
//	(newfingerprinter.1) A blank cacheDir is an error; a missing cache
//	directory is created on the first write. (S2)
func NewFingerprinter(ext Extractor, params Params, cacheDir string) (Fingerprinter, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return nil, fmt.Errorf("series: new fingerprinter: cacheDir must not be blank")
	}
	return &fingerprinter{ext: ext, params: params, cacheDir: cacheDir}, nil
}

// fingerprinter serves a matching cache entry and decodes only on a miss. It
// holds no state between calls, so one instance serves concurrent episodes.
// (S2, R2)
type fingerprinter struct {
	ext      Extractor
	params   Params
	cacheDir string
}

// Ensure returns the cached fingerprint whose identity matches the request, or
// decodes ep once, writes the fingerprint atomically and returns it.
//
//	(fingerprinter.ensure.3) (fingerprinter.ensure.4) (fingerprinter.ensure.5)
func (f *fingerprinter) Ensure(ctx context.Context, ep Episode) (Fingerprint, error) {
	want := f.identity(ep)
	path := f.cachePath(ep.ID)
	if cached, ok := readFingerprint(path, want); ok {
		return cached, nil
	}
	fp, err := f.fingerprint(ctx, ep, want)
	if err != nil {
		return Fingerprint{}, err
	}
	if err := writeFingerprint(path, fp); err != nil {
		return Fingerprint{}, err
	}
	return fp, nil
}

// identity is the fingerprint header the request asks for, before any frame
// exists.
//
//	(fingerprinter.ensure.7)
func (f *fingerprinter) identity(ep Episode) Fingerprint {
	return Fingerprint{
		ItemID:  ep.ID,
		Size:    ep.Size,
		ModTime: ep.ModTime,
		Version: f.params.FingerprintVersion,
		Window:  f.params.Window,
	}
}

// fingerprint decodes ep once and turns its spans into the frame timeline.
//
//	(fingerprinter.ensure.5)
func (f *fingerprinter) fingerprint(ctx context.Context, ep Episode, identity Fingerprint) (Fingerprint, error) {
	if f.ext == nil {
		return Fingerprint{}, fmt.Errorf("series: fingerprint %q: no extractor", ep.ID)
	}
	spans, err := f.ext.Extract(ctx, ep.Path, f.params.Window)
	if err != nil {
		return Fingerprint{}, fmt.Errorf("series: fingerprint %q: %w", ep.ID, err)
	}
	identity.Frames = framesOf(spans, f.params)
	return identity, nil
}

// cachePath is <cacheDir>/series/fingerprints/<itemId>.json.
//
//	(fingerprinter.ensure.4)
func (f *fingerprinter) cachePath(itemID string) string {
	return filepath.Join(f.cacheDir, "series", "fingerprints", itemID+".json")
}

// readFingerprint returns the cached fingerprint at path when it decodes and
// carries want's identity. A missing, unreadable, corrupt or stale file is a
// miss, never an error: the episode is decoded and the file replaced.
//
//	(fingerprinter.ensure.3)
func readFingerprint(path string, want Fingerprint) (Fingerprint, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Fingerprint{}, false
	}
	var got Fingerprint
	if err := json.Unmarshal(raw, &got); err != nil {
		return Fingerprint{}, false
	}
	if !sameIdentity(got, want) {
		return Fingerprint{}, false
	}
	return got, true
}

// sameIdentity reports whether got was made from the same file and parameters
// as want: version, item id, size, mtime and window.
//
//	(fingerprinter.ensure.3)
func sameIdentity(got, want Fingerprint) bool {
	return got.Version == want.Version &&
		got.ItemID == want.ItemID &&
		got.Size == want.Size &&
		got.ModTime.Equal(want.ModTime) &&
		got.Window == want.Window
}

// writeFingerprint writes fp to path through a temporary file in the same
// directory and a rename, so a reader sees either the old or the new file.
//
//	(fingerprinter.ensure.4)
func writeFingerprint(path string, fp Fingerprint) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("series: create fingerprint cache dir %q: %w", dir, err)
	}
	raw, err := json.Marshal(fp)
	if err != nil {
		return fmt.Errorf("series: encode fingerprint %q: %w", fp.ItemID, err)
	}
	tmp, err := os.CreateTemp(dir, ".fingerprint-*.tmp")
	if err != nil {
		return fmt.Errorf("series: fingerprint temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	if err := writeAndClose(tmp, raw); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("series: write fingerprint cache %q: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("series: replace fingerprint cache %q: %w", path, err)
	}
	return nil
}

// writeAndClose writes raw to f and closes it, reporting whichever step failed.
func writeAndClose(f *os.File, raw []byte) error {
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// framesOf builds the frame timeline of every decoded span in ascending order.
//
//	(fingerprinter.ensure.1) (fingerprinter.ensure.2)
func framesOf(spans []AudioSpan, p Params) []Frame {
	layout := newFrameLayout(p)
	frames := []Frame{}
	for _, span := range spans {
		frames = append(frames, layout.frames(span)...)
	}
	return frames
}

const (
	bandLowHz        = 40.0
	bandHighHz       = 4000.0
	bandEnergyFloor  = 1e-12
	flatVectorEps    = 1e-12
	frameTimeEpsilon = 1e-9
)

// frameLayout is the per-Params analysis layout: the samples of one window,
// the FFT size it is zero-padded to and the band edges. One layout serves every
// frame of one Ensure, so its scratch buffer and twiddle table are reused
// instead of allocated per frame.
type frameLayout struct {
	params    Params
	windowLen int
	fftSize   int
	edges     []float64
	buf       []complex128
	twiddle   []complex128
}

func newFrameLayout(p Params) frameLayout {
	windowLen := int(math.Round(p.FrameWindowSec * float64(p.SampleRate)))
	return frameLayout{
		params:    p,
		windowLen: windowLen,
		fftSize:   nextPow2(windowLen),
		edges:     bandEdges(p.Bands, p.SampleRate),
	}
}

// frames returns the frames of one span: one every HopSec from the span's
// first sample while the window stays inside the span's audio, each at the
// window's absolute media time.
//
//	(fingerprinter.ensure.1) (fingerprinter.ensure.2)
func (l *frameLayout) frames(span AudioSpan) []Frame {
	if l.windowLen <= 0 || l.params.HopSec <= 0 || l.params.SampleRate <= 0 {
		return nil
	}
	duration := float64(len(span.PCM)) / float64(l.params.SampleRate)
	var frames []Frame
	for k := 0; ; k++ {
		offset := float64(k) * l.params.HopSec
		if offset+l.params.FrameWindowSec > duration+frameTimeEpsilon {
			break
		}
		start := int(math.Round(offset * float64(l.params.SampleRate)))
		if start+l.windowLen > len(span.PCM) {
			break
		}
		frames = append(frames, l.frame(span.PCM[start:start+l.windowLen], span.StartSec+offset))
	}
	return frames
}

// frame reduces one window to its RMS and, unless silent, its unit band
// vector.
//
//	(fingerprinter.ensure.1)
func (l *frameLayout) frame(window []int16, atSec float64) Frame {
	rms := rmsOf(window)
	if rms < l.params.MinRMS {
		return Frame{AtSec: atSec, RMS: rms, Silent: true}
	}
	return Frame{AtSec: atSec, RMS: rms, Vector: unitVector(l.bandEnergies(window))}
}

// rmsOf returns the root mean square of window, samples read as [-1, 1).
//
//	(fingerprinter.ensure.1)
func rmsOf(window []int16) float64 {
	if len(window) == 0 {
		return 0
	}
	sum := 0.0
	for _, sample := range window {
		value := float64(sample) / 32768.0
		sum += value * value
	}
	return math.Sqrt(sum / float64(len(window)))
}

// bandEnergies sums the Hann-windowed power spectrum into the log-spaced bands
// over 40-4000 Hz, one energy per band.
//
//	(fingerprinter.ensure.1)
func (l *frameLayout) bandEnergies(window []int16) []float64 {
	bands := len(l.edges) - 1
	if bands <= 0 {
		return nil
	}
	energies := make([]float64, bands)
	spectrum := l.spectrum(window)
	for bin := range l.fftSize/2 + 1 {
		value := spectrum[bin]
		freq := float64(bin) * float64(l.params.SampleRate) / float64(l.fftSize)
		if band := bandOf(freq, l.edges); band >= 0 {
			energies[band] += real(value)*real(value) + imag(value)*imag(value)
		}
	}
	return energies
}

// bandEdges returns bands+1 geometric band edges from 40 Hz to 4000 Hz (or the
// Nyquist frequency when that is lower).
//
//	(fingerprinter.ensure.1)
func bandEdges(bands, sampleRate int) []float64 {
	if bands <= 0 {
		return []float64{bandLowHz}
	}
	high := bandHighHz
	if nyquist := float64(sampleRate) / 2; nyquist < high {
		high = nyquist
	}
	ratio := high / bandLowHz
	edges := make([]float64, bands+1)
	for k := range edges {
		edges[k] = bandLowHz * math.Pow(ratio, float64(k)/float64(bands))
	}
	return edges
}

// bandOf returns the band holding freq, or -1 when it falls outside them.
//
//	(fingerprinter.ensure.1)
func bandOf(freq float64, edges []float64) int {
	for k := 0; k+1 < len(edges); k++ {
		if freq >= edges[k] && freq < edges[k+1] {
			return k
		}
	}
	return -1
}

// unitVector mean-centres the log band energies and scales them to a unit
// vector. A flat spectrum has no direction: it yields Bands zeros instead of a
// division by zero.
//
//	(fingerprinter.ensure.1)
func unitVector(bands []float64) []float32 {
	centred := meanCentredLogs(bands)
	norm := 0.0
	for _, value := range centred {
		norm += value * value
	}
	norm = math.Sqrt(norm)
	if norm < flatVectorEps || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return make([]float32, len(bands))
	}
	vector := make([]float32, len(centred))
	for i, value := range centred {
		vector[i] = float32(value / norm)
	}
	return vector
}

// meanCentredLogs returns log(energy+floor) per band, minus the mean.
//
//	(fingerprinter.ensure.1)
func meanCentredLogs(bands []float64) []float64 {
	if len(bands) == 0 {
		return nil
	}
	logs := make([]float64, len(bands))
	mean := 0.0
	for i, energy := range bands {
		logs[i] = math.Log(energy + bandEnergyFloor)
		mean += logs[i]
	}
	mean /= float64(len(bands))
	for i := range logs {
		logs[i] -= mean
	}
	return logs
}

// spectrum returns the DFT of the Hann-windowed, zero-padded window in the
// layout's scratch buffer. It reads no clock, map or random source, so equal
// samples always return equal coefficients. (R2)
//
//	(fingerprinter.ensure.1) (fingerprinter.ensure.6)
func (l *frameLayout) spectrum(window []int16) []complex128 {
	if l.buf == nil {
		l.buf = make([]complex128, l.fftSize)
		l.twiddle = twiddles(l.fftSize)
	}
	for i := range l.buf {
		l.buf[i] = 0
	}
	for i, sample := range window {
		if i >= l.fftSize {
			break
		}
		l.buf[i] = complex(hann(i, len(window))*float64(sample)/32768.0, 0)
	}
	fft(l.buf, l.twiddle)
	return l.buf
}

// hann is the Hann window coefficient at i of n samples.
//
//	(fingerprinter.ensure.1)
func hann(i, n int) float64 {
	if n <= 1 {
		return 1
	}
	return 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
}

// fft is an in-place radix-2 Cooley-Tukey transform of a power-of-two length
// using the n/2 roots of unity in twiddle.
//
//	(fingerprinter.ensure.1)
func fft(x []complex128, twiddle []complex128) {
	n := len(x)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		stride := n / size
		for start := 0; start < n; start += size {
			for k := range half {
				w := twiddle[k*stride]
				u := x[start+k]
				v := x[start+k+half] * w
				x[start+k] = u + v
				x[start+k+half] = u - v
			}
		}
	}
}

// twiddles returns the n/2 roots of unity the stages of an n-point transform
// read.
func twiddles(n int) []complex128 {
	w := make([]complex128, n/2)
	for k := range w {
		angle := -2 * math.Pi * float64(k) / float64(n)
		w[k] = complex(math.Cos(angle), math.Sin(angle))
	}
	return w
}

// nextPow2 returns the smallest power of two that is at least n.
func nextPow2(n int) int {
	size := 1
	for size < n {
		size <<= 1
	}
	return size
}
