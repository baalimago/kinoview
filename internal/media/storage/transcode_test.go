package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/baalimago/kinoview/internal/model"
)

func Test_store_prepareTVRemuxes(t *testing.T) {
	source := make51MKV(t)
	cacheDir := t.TempDir()
	s := NewStore(
		WithStorePath(t.TempDir()),
		WithTranscodeCacheDir(cacheDir),
	)
	s.subtitleManager = &mockSubtitleManager{shouldReturn: model.MediaInfo{
		Streams: []model.Stream{
			{Index: 0, CodecType: "video", CodecName: "h264"},
			{Index: 1, CodecType: "audio", CodecName: "dts", Channels: 6},
		},
	}}
	s.cache = map[string]model.Item{
		"hunt": {
			ID:       "hunt",
			Name:     "Hunt.for.the.Wilderpeople.mkv",
			Path:     source,
			MIMEType: "video/x-matroska",
		},
	}

	s.prepareTVRemuxes(context.Background())

	cached := filepath.Join(cacheDir, "hunt.mkv")
	info, err := os.Stat(cached)
	if err != nil {
		t.Fatalf("cached remux missing: %v", err)
	}
	if info.Size() == 0 {
		t.Fatal("cached remux is empty")
	}
}
