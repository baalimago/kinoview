package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/baalimago/kinoview/internal/model"
)

const cueCacheVersion = 2

type cueManifest struct {
	Version int `json:"version"`
	model.CueSheet
}

// CueSheet extracts and caches bitmap subtitle cues as media-sized RGBA PNGs.
func (m *Manager) CueSheet(item model.Item, streamIndex int) (model.CueSheet, error) {
	cacheDir := m.cueDir(item, streamIndex)
	if sheet, ok := loadCueSheet(cacheDir); ok {
		return sheet, nil
	}

	m.extractionMu.Lock()
	defer m.extractionMu.Unlock()
	if sheet, ok := loadCueSheet(cacheDir); ok {
		return sheet, nil
	}

	sheet, err := m.buildCueSheet(item, streamIndex, cacheDir)
	if err != nil {
		return model.CueSheet{}, fmt.Errorf("build bitmap subtitle cue sheet: %w", err)
	}
	return sheet, nil
}

func (m *Manager) buildCueSheet(item model.Item, streamIndex int, cacheDir string) (model.CueSheet, error) {
	info, err := m.Find(item)
	if err != nil {
		return model.CueSheet{}, fmt.Errorf("find media info: %w", err)
	}
	width, height, duration, err := cueMediaProperties(info, streamIndex)
	if err != nil {
		return model.CueSheet{}, err
	}

	tmpDir, err := os.MkdirTemp(m.storePath, ".cues-*")
	if err != nil {
		return model.CueSheet{}, fmt.Errorf("create cue temp directory: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	supPath := filepath.Join(tmpDir, "track.sup")
	if err := m.extractSUP(item, streamIndex, supPath); err != nil {
		return model.CueSheet{}, err
	}
	sheet := model.CueSheet{Width: width, Height: height, Cues: []model.SubtitleCue{}}
	if err := renderPGSCues(supPath, tmpDir, duration, &sheet); err != nil {
		return model.CueSheet{}, err
	}
	if err := os.Remove(supPath); err != nil {
		return model.CueSheet{}, fmt.Errorf("remove temporary SUP: %w", err)
	}
	if err := writeCueManifest(tmpDir, sheet); err != nil {
		return model.CueSheet{}, err
	}
	if err := os.RemoveAll(cacheDir); err != nil {
		return model.CueSheet{}, fmt.Errorf("remove incomplete cue cache: %w", err)
	}
	if err := os.Rename(tmpDir, cacheDir); err != nil {
		return model.CueSheet{}, fmt.Errorf("publish cue cache: %w", err)
	}
	return sheet, nil
}

func renderPGSCues(supPath, dir string, duration float64, sheet *model.CueSheet) error {
	file, err := os.Open(supPath)
	if err != nil {
		return fmt.Errorf("open extracted SUP: %w", err)
	}
	defer file.Close()

	activeCue := -1
	err = decodePGS(file, func(composition pgsComposition) error {
		if activeCue >= 0 {
			sheet.Cues[activeCue].End = composition.PTS
			activeCue = -1
		}
		if pgsImageEmpty(composition.Image) {
			return nil
		}
		name := fmt.Sprintf("%04d.png", len(sheet.Cues)+1)
		if err := writeCuePNG(filepath.Join(dir, name), composition); err != nil {
			return err
		}
		sheet.Cues = append(sheet.Cues, model.SubtitleCue{Start: composition.PTS, End: duration, Image: name})
		activeCue = len(sheet.Cues) - 1
		return nil
	})
	if err != nil {
		return fmt.Errorf("parse extracted SUP: %w", err)
	}
	if len(sheet.Cues) > 0 {
		last := &sheet.Cues[len(sheet.Cues)-1]
		if last.End <= last.Start {
			last.End = duration
		}
	}
	return validateCueIntervals(sheet.Cues)
}

func validateCueIntervals(cues []model.SubtitleCue) error {
	for i, cue := range cues {
		if cue.End <= cue.Start {
			return fmt.Errorf("cue %d has invalid interval %.3f-%.3f", i+1, cue.Start, cue.End)
		}
		if i > 0 && (cue.Start <= cues[i-1].Start || cue.Start < cues[i-1].End) {
			return fmt.Errorf("cue %d does not strictly follow cue %d", i+1, i)
		}
	}
	return nil
}

func writeCuePNG(path string, composition pgsComposition) error {
	file, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create cue PNG: %w", err)
	}
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(file, composition.Image); err != nil {
		file.Close()
		return fmt.Errorf("encode cue PNG: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close cue PNG: %w", err)
	}
	return nil
}

func writeCueManifest(dir string, sheet model.CueSheet) error {
	data, err := json.Marshal(cueManifest{Version: cueCacheVersion, CueSheet: sheet})
	if err != nil {
		return fmt.Errorf("marshal cue sheet: %w", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cues.json"), data, 0o644); err != nil {
		return fmt.Errorf("write cue sheet: %w", err)
	}
	return nil
}

func cueMediaProperties(info model.MediaInfo, streamIndex int) (int, int, float64, error) {
	var selected *model.Stream
	var width, height int
	var duration float64
	for i := range info.Streams {
		s := &info.Streams[i]
		if s.Index == streamIndex {
			selected = s
		}
		if s.CodecType == "video" && width == 0 && s.Width > 0 && s.Height > 0 {
			width, height = s.Width, s.Height
		}
		if parsed, err := strconv.ParseFloat(s.Duration, 64); err == nil && parsed > duration {
			duration = parsed
		}
		if parsed, ok := parseClockDuration(s.Tags.Duration); ok && parsed > duration {
			duration = parsed
		}
	}
	if selected == nil || selected.CodecName != "hdmv_pgs_subtitle" {
		return 0, 0, 0, fmt.Errorf("stream %d is not a PGS bitmap subtitle", streamIndex)
	}
	if width == 0 && selected.Width > 0 && selected.Height > 0 {
		width, height = selected.Width, selected.Height
	}
	if width == 0 || height == 0 {
		return 0, 0, 0, fmt.Errorf("media has no subtitle canvas dimensions")
	}
	return width, height, duration, nil
}

func parseClockDuration(value string) (float64, bool) {
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0, false
	}
	hours, hourErr := strconv.ParseFloat(parts[0], 64)
	minutes, minuteErr := strconv.ParseFloat(parts[1], 64)
	seconds, secondErr := strconv.ParseFloat(parts[2], 64)
	if hourErr != nil || minuteErr != nil || secondErr != nil {
		return 0, false
	}
	return hours*3600 + minutes*60 + seconds, true
}

func (m *Manager) extractSUP(item model.Item, streamIndex int, output string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	args := []string{"-y", "-i", item.Path, "-map", fmt.Sprintf("0:%d", streamIndex), "-c:s", "copy", "-f", "sup", output}
	if err := m.runner.Run(ctx, "ffmpeg", args...); err != nil {
		return fmt.Errorf("extract SUP: %w", err)
	}
	return nil
}

func loadCueSheet(dir string) (model.CueSheet, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "cues.json"))
	if err != nil {
		return model.CueSheet{}, false
	}
	var manifest cueManifest
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.Version != cueCacheVersion || manifest.Width <= 0 || manifest.Height <= 0 {
		return model.CueSheet{}, false
	}
	for _, cue := range manifest.Cues {
		info, err := os.Stat(filepath.Join(dir, cue.Image))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return model.CueSheet{}, false
		}
	}
	return manifest.CueSheet, true
}

func (m *Manager) cueDir(item model.Item, streamIndex int) string {
	return filepath.Join(m.storePath, fmt.Sprintf("%s_%d_cues", item.ID, streamIndex))
}

// CueImagePath resolves one plain PNG filename within a published cue cache.
func (m *Manager) CueImagePath(item model.Item, streamIndex int, name string) (string, error) {
	if name == "" || name == "." || filepath.Ext(name) != ".png" || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return "", fmt.Errorf("invalid cue image name %q", name)
	}
	path := filepath.Join(m.cueDir(item, streamIndex), name)
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("stat cue image: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("cue image is not a regular file")
	}
	return path, nil
}
