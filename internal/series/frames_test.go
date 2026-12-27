package series

import (
	"strings"
	"testing"
)

func TestNewFrameRenderer_NilRunner(t *testing.T) {
	t.Parallel()
	t.Run("newframerenderer.1 a nil runner is a constructor error", func(t *testing.T) {
		renderer, err := NewFrameRenderer(nil, DefaultParams())
		if err == nil {
			t.Fatal("expected an error for a nil runner")
		}
		if !strings.Contains(err.Error(), "runner") {
			t.Fatalf("expected the error to name the runner, got %v", err)
		}
		if renderer != nil {
			t.Fatalf("expected no renderer for a nil runner, got %v", renderer)
		}
	})
}
