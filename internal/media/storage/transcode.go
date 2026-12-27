package storage

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/kinoview/internal/model"
)

// WithTranscodeCacheDir sets where TV-ready remuxes are cached.
func WithTranscodeCacheDir(dir string) StoreOption {
	return func(s *store) {
		s.transcodeCacheDir = dir
	}
}

func isMKV(item model.Item) bool {
	return strings.HasSuffix(strings.ToLower(item.Name), ".mkv")
}

func (s *store) tvRemuxPath(item model.Item) string {
	return filepath.Join(s.transcodeCacheDir, item.ID+".mkv")
}

func (s *store) freshTVRemux(item model.Item) (string, bool) {
	if s.transcodeCacheDir == "" {
		return "", false
	}
	cachePath := s.tvRemuxPath(item)
	ci, err := os.Stat(cachePath)
	if err != nil || !ci.Mode().IsRegular() || ci.Size() == 0 {
		return "", false
	}
	si, err := os.Stat(item.Path)
	if err != nil || ci.ModTime().Before(si.ModTime()) {
		return "", false
	}
	return cachePath, true
}

// ensureTVRemux returns a cached MKV that copies the source video and carries
// stereo AAC audio. The audio encode runs once offline, so SmartTV playback
// does not transcode on the host.
func (s *store) ensureTVRemux(ctx context.Context, item model.Item) (string, error) {
	if p, ok := s.freshTVRemux(item); ok {
		return p, nil
	}
	s.transcodeMu.Lock()
	defer s.transcodeMu.Unlock()
	if p, ok := s.freshTVRemux(item); ok {
		return p, nil
	}
	return s.buildTVRemux(ctx, item)
}

func (s *store) buildTVRemux(ctx context.Context, item model.Item) (string, error) {
	if s.transcodeCacheDir == "" {
		return "", fmt.Errorf("transcode cache dir is not set")
	}
	if err := os.MkdirAll(s.transcodeCacheDir, 0o755); err != nil {
		return "", fmt.Errorf("create transcode cache dir: %w", err)
	}
	tmp, err := os.CreateTemp(s.transcodeCacheDir, item.ID+"-*.mkv")
	if err != nil {
		return "", fmt.Errorf("create temp remux: %w", err)
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath)

	args := []string{
		"-y", "-loglevel", "error",
		"-i", item.Path,
		"-vcodec", "copy",
		"-acodec", "aac", "-ac", "2", "-b:a", "192k", "-aac_coder", "fast",
		"-sn", "-dn",
		"-f", "matroska",
		tmpPath,
	}
	out, err := exec.CommandContext(ctx, ffmpegLookPath, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("ffmpeg remux %v: %w: %s", item.Name, err, strings.TrimSpace(string(out)))
	}

	cachePath := s.tvRemuxPath(item)
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return "", fmt.Errorf("store remux: %w", err)
	}
	ancli.Okf("prepared SmartTV remux for %v", item.Name)
	return cachePath, nil
}

func (s *store) prepareTVRemuxes(ctx context.Context) {
	if s.subtitleManager == nil || s.transcodeCacheDir == "" {
		return
	}
	for _, item := range s.Snapshot() {
		if ctx.Err() != nil {
			return
		}
		if !isMKV(item) {
			continue
		}
		if _, ok := s.freshTVRemux(item); ok || !s.smartTVNeedsRemux(item) {
			continue
		}
		if _, err := s.ensureTVRemux(ctx, item); err != nil && ctx.Err() == nil {
			ancli.Warnf("prepare SmartTV remux for %v: %v", item.Name, err)
		}
	}
}
