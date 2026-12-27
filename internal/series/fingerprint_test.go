package series

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewFingerprinter_BlankCacheDir(t *testing.T) {
	t.Parallel()
	t.Run("newfingerprinter.1 a blank cacheDir is an error naming cacheDir", func(t *testing.T) {
		for _, cacheDir := range []string{"", " ", "\t\n"} {
			fp, err := NewFingerprinter(&fakeExtractor{}, DefaultParams(), cacheDir)
			if err == nil {
				t.Fatalf("expected an error for cacheDir %q", cacheDir)
			}
			if !strings.Contains(err.Error(), "cacheDir") {
				t.Fatalf("expected the error to name cacheDir, got %v", err)
			}
			if fp != nil {
				t.Fatalf("expected no fingerprinter for cacheDir %q, got %v", cacheDir, fp)
			}
		}
	})
}

func TestFingerprinter_CreatesCacheDir(t *testing.T) {
	t.Parallel()
	t.Run("newfingerprinter.1 a missing cache directory is created on the first write", func(t *testing.T) {
		cacheDir := filepath.Join(t.TempDir(), "cache", "under", "config")
		ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, DefaultParams().SampleRate)}}}
		fp, err := NewFingerprinter(ext, DefaultParams(), cacheDir)
		if err != nil {
			t.Fatalf("NewFingerprinter: %v", err)
		}
		if _, err := fp.Ensure(context.Background(), testEpisode("ep1")); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if _, err := os.Stat(fingerprintCachePath(cacheDir, "ep1")); err != nil {
			t.Fatalf("expected the cache file under the created directory: %v", err)
		}
	})
}

func TestFingerprinter_CacheWriteFailure(t *testing.T) {
	t.Parallel()
	t.Run("fingerprinter.ensure.4 a cache directory that cannot be created is an error and the decode result is not returned", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "cache")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("write the blocking file: %v", err)
		}
		ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: tone(1, 440, DefaultParams().SampleRate)}}}
		fp, err := NewFingerprinter(ext, DefaultParams(), blocker)
		if err != nil {
			t.Fatalf("NewFingerprinter: %v", err)
		}
		got, err := fp.Ensure(context.Background(), testEpisode("ep1"))
		if err == nil {
			t.Fatal("expected an error when the cache directory cannot be created")
		}
		if len(got.Frames) != 0 {
			t.Fatalf("expected no fingerprint on a cache write failure, got %d frames", len(got.Frames))
		}
		raw, readErr := os.ReadFile(blocker)
		if readErr != nil {
			t.Fatalf("read the blocking file: %v", readErr)
		}
		if string(raw) != "not a directory" {
			t.Fatalf("expected the blocking file to stay untouched, got %q", raw)
		}
	})
}

func TestFingerprinter_NilExtractor(t *testing.T) {
	t.Parallel()
	t.Run("fingerprinter.ensure.5 a nil extractor is an error and leaves no cache file", func(t *testing.T) {
		cacheDir := t.TempDir()
		fp, err := NewFingerprinter(nil, DefaultParams(), cacheDir)
		if err != nil {
			t.Fatalf("NewFingerprinter: %v", err)
		}
		if _, err := fp.Ensure(context.Background(), testEpisode("ep1")); err == nil {
			t.Fatal("expected an error from a nil extractor")
		}
		if _, statErr := os.Stat(fingerprintCachePath(cacheDir, "ep1")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected no cache file, got %v", statErr)
		}
	})
}

func TestFingerprinter_ZeroParams(t *testing.T) {
	t.Parallel()
	t.Run("fingerprinter.ensure.1 a zero hop, window and sample rate yield no frames and no panic", func(t *testing.T) {
		ext := &fakeExtractor{spans: []AudioSpan{{StartSec: 0, PCM: make([]int16, 8000)}}}
		fp, err := NewFingerprinter(ext, Params{}, t.TempDir())
		if err != nil {
			t.Fatalf("NewFingerprinter: %v", err)
		}
		got, err := fp.Ensure(context.Background(), testEpisode("ep1"))
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if len(got.Frames) != 0 {
			t.Fatalf("expected no frames for zero parameters, got %d", len(got.Frames))
		}
	})
}
