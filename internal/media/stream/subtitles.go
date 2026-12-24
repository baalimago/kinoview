package stream

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/go_away_boilerplate/pkg/misc"
	"github.com/baalimago/kinoview/internal/model"
)

// CommandRunner abstracts exec.Command for testing purposes
type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) error
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

type defaultRunner struct{}

func (d defaultRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	// Capture stderr for debugging/logging, similar to original implementation
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return fmt.Errorf("%w: %s", err, stderr.String())
	}
	return nil
}

func (d defaultRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return out, nil
}

type Manager struct {
	storePath         string
	subtitleCachePath string
	runner            CommandRunner

	debug bool

	// mediaCache caches the ffprobe results to avoid repeated scanning
	mediaCache map[string]model.MediaInfo
	mediaMu    sync.RWMutex

	// extractions prevents multiple extractions of the same subtitle at once
	// without letting one stalled stream block every other extraction.
	extractions keyedLocker
}

const extractionTimeout = 15 * time.Minute

// keyedLocker serializes work per key. A stalled extraction on one key does
// not block callers using another key.
type keyedLocker struct {
	mu    sync.Mutex
	locks map[string]*keyedLock
}

type keyedLock struct {
	owner   chan struct{}
	waiters int
}

// Lock acquires the lock for key and returns its release function.
func (k *keyedLocker) Lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = make(map[string]*keyedLock)
	}
	l, ok := k.locks[key]
	if !ok {
		l = &keyedLock{owner: make(chan struct{}, 1)}
		k.locks[key] = l
	}
	l.waiters++
	k.mu.Unlock()

	l.owner <- struct{}{}
	return func() {
		<-l.owner
		k.mu.Lock()
		l.waiters--
		if l.waiters == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

type Option func(*Manager)

func WithStoragePath(path string) Option {
	return func(m *Manager) {
		m.storePath = path
	}
}

// WithSubtitleCachePath sets the directory where downloaded subtitles are cached.
// In findExternal, <subtitleCachePath>/subtitles/<item.ID>/ will be scanned.
func WithSubtitleCachePath(path string) Option {
	return func(m *Manager) {
		m.subtitleCachePath = path
	}
}

// withRunner is internal, used for injection in tests
func withRunner(r CommandRunner) Option {
	return func(m *Manager) {
		m.runner = r
	}
}

func NewManager(opts ...Option) (*Manager, error) {
	// Default to a folder in user config if not specified
	defaultPath := "subtitles"
	cfg, err := os.UserConfigDir()
	if err == nil {
		defaultPath = filepath.Join(cfg, "kinoview", "stream")
	}

	m := &Manager{
		storePath:  defaultPath,
		runner:     defaultRunner{},
		mediaCache: make(map[string]model.MediaInfo),
	}

	if misc.Truthy(os.Getenv("DEBUG")) || misc.Truthy(os.Getenv("DEBUG_SUBS")) {
		m.debug = true
	}

	for _, opt := range opts {
		opt(m)
	}

	// Ensure storage directory exists
	if err := os.MkdirAll(m.storePath, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create subtitle storage directory: %w", err)
	}

	return m, nil
}

// Find media info (subtitles/streams) for an item using ffprobe.
// Checks memory cache first. Also discovers external sidecar subtitle files
// and appends them as synthetic subtitle streams.
func (m *Manager) Find(item model.Item) (model.MediaInfo, error) {
	m.mediaMu.RLock()
	info, exists := m.mediaCache[item.ID]
	m.mediaMu.RUnlock()
	if exists {
		// Re-scan external subtitles on every call — sidecar files
		// may have been added or removed since the last cache.
		info = m.stripExternal(info)
		extStreams := m.findExternal(item)
		info.Streams = append(info.Streams, extStreams...)
		m.mediaMu.Lock()
		m.mediaCache[item.ID] = info
		m.mediaMu.Unlock()
		return info, nil
	}

	// We use a short timeout for probe operations to avoid blocking indefinitely
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	args := []string{
		"-i", item.Path,
		"-v", "quiet",
		"-print_format", "json",
		"-show_streams",
	}

	out, err := m.runner.Output(ctx, "ffprobe", args...)
	if err != nil {
		return model.MediaInfo{}, fmt.Errorf("ffprobe failed for %s: %w", item.Name, err)
	}

	if err := json.Unmarshal(out, &info); err != nil {
		return model.MediaInfo{}, fmt.Errorf("failed to unmarshal media info: %w", err)
	}
	markBitmapSubtitles(info.Streams)

	// Discover external sidecar subtitles and merge them in.
	extStreams := m.findExternal(item)
	info.Streams = append(info.Streams, extStreams...)

	m.mediaMu.Lock()
	m.mediaCache[item.ID] = info
	m.mediaMu.Unlock()

	return info, nil
}

// bitmapSubtitleCodecs lists subtitle codecs that ffmpeg can only convert to
// other bitmap formats. The browser renders these through cue images.
var bitmapSubtitleCodecs = map[string]bool{
	"hdmv_pgs_subtitle": true,
	"dvd_subtitle":      true,
	"dvb_subtitle":      true,
	"xsub":              true,
}

func markBitmapSubtitles(streams []model.Stream) {
	for i := range streams {
		streams[i].Bitmap = bitmapSubtitleCodecs[streams[i].CodecName]
	}
}

// stripExternal returns a copy of info with all external (sidecar) streams removed.
// External streams are identified by non-empty ExternalPath.
func (m *Manager) stripExternal(info model.MediaInfo) model.MediaInfo {
	filtered := make([]model.Stream, 0, len(info.Streams))
	for _, s := range info.Streams {
		if s.ExternalPath == "" {
			filtered = append(filtered, s)
		}
	}
	return model.MediaInfo{Streams: filtered}
}

// findExternal discovers sidecar subtitle files (.srt, .vtt) near the media item.
// Returns synthetic Stream entries with negative indices and ExternalPath set.
//
// Patterns scanned:
//  1. {dir}/Subs/{basename}/*.srt, *.vtt       (exact match on episode dir)
//  2. {subtitleCachePath}/subtitles/{item.ID}/*.srt, *.vtt (downloaded cache)
//  3. {dir}/{basename}.srt, {basename}.vtt      (same-name sidecar)
//  4. {dir}/Subs/*.srt, *.vtt                   (flat Subs directory fallback)
//  5. item.SubtitlePaths                        (user-specified associations)
//
// Indices start from -1, decrementing.
func (m *Manager) findExternal(item model.Item) []model.Stream {
	dir := filepath.Dir(item.Path)
	basename := strings.TrimSuffix(item.Name, filepath.Ext(item.Name))

	var paths []string

	// Pattern 1: Subs/{basename}/*.srt, *.vtt
	subsDir := filepath.Join(dir, "Subs", basename)
	paths = append(paths, globFiles(subsDir)...)

	// Pattern 2: subtitle cache path (<cache>/subtitles/<item.ID>/*.srt, *.vtt)
	if m.subtitleCachePath != "" {
		cacheDir := filepath.Join(m.subtitleCachePath, "subtitles", item.ID)
		paths = append(paths, globFiles(cacheDir)...)
	}

	// Pattern 3: {basename}.srt, {basename}.vtt in same dir
	paths = append(paths, sidecarFiles(dir, basename)...)

	// Pattern 4: flat Subs/*.srt, *.vtt
	flatSubsDir := filepath.Join(dir, "Subs")
	paths = append(paths, globFiles(flatSubsDir)...)

	// Pattern 5: user-specified SubtitlePaths — validate existence
	for _, p := range item.SubtitlePaths {
		if _, err := os.Stat(p); err == nil {
			paths = append(paths, p)
		}
	}

	// Deduplicate
	seen := make(map[string]bool)
	var unique []string
	for _, p := range paths {
		if !seen[p] {
			seen[p] = true
			unique = append(unique, p)
		}
	}

	// Build synthetic streams
	var streams []model.Stream
	for i, p := range unique {
		ext := strings.ToLower(filepath.Ext(p))
		codecName := "subrip"
		codecTag := "external_srt"
		if ext == ".vtt" {
			codecName = "webvtt"
			codecTag = "external_vtt"
		}
		// Extract language hint from filename (e.g., "5_English.srt" → "English")
		lang := extractLanguage(p)
		streams = append(streams, model.Stream{
			Index:          -(1 + i), // negative indices: -1, -2, -3...
			CodecName:      codecName,
			CodecLongName:  "External " + strings.ToUpper(codecName) + " subtitle",
			CodecType:      "subtitle",
			CodecTagString: codecTag,
			ExternalPath:   p,
			Tags: model.Tags{
				Language: lang,
				Title:    filepath.Base(p),
			},
		})
	}

	return streams
}

// globFiles returns files matching pattern *.srt or *.vtt in the given directory.
// Silently handles non-existent directories.
func globFiles(dir string) []string {
	var files []string
	for _, ext := range []string{"*.srt", "*.vtt"} {
		matches, err := filepath.Glob(filepath.Join(dir, ext))
		if err != nil {
			continue
		}
		files = append(files, matches...)
	}
	return files
}

// sidecarFiles checks for basename.srt and basename.vtt in the given directory.
func sidecarFiles(dir, basename string) []string {
	var files []string
	for _, ext := range []string{".srt", ".vtt"} {
		p := filepath.Join(dir, basename+ext)
		if _, err := os.Stat(p); err == nil {
			files = append(files, p)
		}
	}
	return files
}

// extractLanguage attempts to extract a language string from the filename.
// e.g., "5_English.srt" → "eng", "English.srt" → "eng"
func extractLanguage(path string) string {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	// Try splitting on underscore and looking for known languages
	parts := strings.SplitSeq(name, "_")
	for part := range parts {
		pl := strings.ToLower(part)
		switch pl {
		case "english", "eng", "en":
			return "eng"
		case "swedish", "swe", "sv":
			return "swe"
		case "french", "fre", "fr":
			return "fre"
		case "german", "ger", "de":
			return "ger"
		case "spanish", "spa", "es":
			return "spa"
		case "italian", "ita", "it":
			return "ita"
		}
	}
	return "und" // undetermined
}

// Extract subtitles for a specific stream index to .vtt format.
// Stores the result in the configured storePath.
// If the file already exists, returns the path immediately.
//
// For embedded streams (positive index): uses ffmpeg -map 0:<idx>
// For external streams (negative index): converts the sidecar .srt/.vtt file
func (m *Manager) ExtractSubtitles(item model.Item, streamIndex string) (string, error) {
	// Unique filename based on Item ID and stream index
	filename := fmt.Sprintf("%s_%s.vtt", item.ID, streamIndex)
	destPath := filepath.Join(m.storePath, filename)

	if hasCues(destPath) {
		return destPath, nil
	}
	// An empty file is the residue of a failed extraction; extract again.
	os.Remove(destPath)

	// Lock purely to prevent thundering herd on the exact same file
	unlock := m.extractions.Lock(destPath)
	defer unlock()

	// Double check after lock
	if hasCues(destPath) {
		return destPath, nil
	}
	// ffmpeg opens its output before it fails, so it must never write the
	// destination directly: extract to a sibling and publish by rename.
	tmpPath := destPath + ".part"
	defer os.Remove(tmpPath)

	ctx, cancel := context.WithTimeout(context.Background(), extractionTimeout)
	defer cancel()

	// Determine if this is an external subtitle stream (negative index)
	idx, parseErr := strconv.Atoi(streamIndex)
	var args []string
	if parseErr == nil && idx < 0 {
		// External subtitle: look up the file path from cached info.
		// If cache is cold, call Find first to populate it.
		extPath, findErr := m.findExternalPath(item, idx)
		if findErr != nil {
			// Try populating cache via Find, then retry
			if _, findErr2 := m.Find(item); findErr2 == nil {
				extPath, findErr = m.findExternalPath(item, idx)
			}
			if findErr != nil {
				return "", fmt.Errorf("external subtitle not found: %w", findErr)
			}
		}
		args = []string{
			"-y",
			"-i", extPath,
			"-f", "webvtt",
			tmpPath,
		}
	} else {
		// Embedded subtitle: use ffmpeg map
		mapArg := "0:" + streamIndex
		args = []string{
			"-y", // overwrite output files (though we checked existence, good practice for ffmpeg)
			"-i", item.Path,
			"-map", mapArg,
			"-f", "webvtt",
			tmpPath,
		}
	}

	start := time.Now()

	if m.debug {
		ancli.Noticef("Extracting subtitle %s for %s. Command:\nffmpeg %v", streamIndex, item.Name, strings.Join(args, " "))
	}
	if err := m.runner.Run(ctx, "ffmpeg", args...); err != nil {
		return "", fmt.Errorf("ffmpeg extraction failed: %w", err)
	}

	if !hasCues(tmpPath) {
		return "", fmt.Errorf("ffmpeg produced no cues for %s stream %s", item.Name, streamIndex)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return "", fmt.Errorf("failed to publish extracted subtitle: %w", err)
	}

	if m.debug {
		ancli.Okf("Extracted subtitle %s for %s in %v", streamIndex, item.Name, time.Since(start))
	}
	return destPath, nil
}

// hasCues reports whether path holds a subtitle file with at least one cue.
// A bare WebVTT header ("WEBVTT\n") is the residue of a failed extraction and
// must be extracted again (worklog 2026-12-12-subtitle-cache).
func hasCues(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte("-->"))
}

// findExternalPath returns the absolute path to an external subtitle file
// for the given stream index from the cached media info.
func (m *Manager) findExternalPath(item model.Item, index int) (string, error) {
	m.mediaMu.RLock()
	info, ok := m.mediaCache[item.ID]
	m.mediaMu.RUnlock()
	if !ok {
		return "", fmt.Errorf("no cached media info for item %s", item.ID)
	}
	for _, s := range info.Streams {
		if s.Index == index && s.ExternalPath != "" {
			return s.ExternalPath, nil
		}
	}
	return "", fmt.Errorf("external path not found for stream index %d", index)
}
