package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

// fakeFrameRenderer records every render call's requests and answers the
// canned stills or canned error it was built with; with neither, it renders
// one unique JPEG byte run per request, in request order.
type fakeFrameRenderer struct {
	stills   []series.Still
	err      error
	requests [][]series.FrameRequest
}

func (r *fakeFrameRenderer) Render(_ context.Context, requests []series.FrameRequest) ([]series.Still, error) {
	r.requests = append(r.requests, requests)
	if r.err != nil {
		return nil, r.err
	}
	if r.stills != nil {
		return r.stills, nil
	}
	stills := make([]series.Still, 0, len(requests))
	for _, request := range requests {
		stills = append(stills, series.Still{
			ItemID: request.ItemID,
			AtSec:  request.AtSec,
			JPEG:   frameBytes(request.ItemID, request.AtSec),
		})
	}
	return stills, nil
}

// frameBytes is the unique JPEG byte run one request renders to.
func frameBytes(itemID string, atSec float64) []byte {
	return []byte(fmt.Sprintf("jpeg-of-%s-at-%.3f", itemID, atSec))
}

// frameUnit builds a scan unit of n episodes, each with its own path.
func frameUnit(n int) series.ScanUnit {
	unit := series.ScanUnit{ShowKey: "test show", ShowName: "Test Show", Season: 1}
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("ep-%d", i)
		unit.Episodes = append(unit.Episodes, series.Episode{
			ID:      id,
			Name:    id,
			Path:    fmt.Sprintf("/media/test show/s01/%s.mkv", id),
			Size:    int64(i),
			Season:  1,
			Episode: i,
		})
	}
	return unit
}

// framesInputOf builds the tool input for the given frame entries.
func framesInputOf(entries ...map[string]any) models.Input {
	return models.Input{"frames": entries}
}

// frameEntry is one {itemId, atSec} entry the model sends.
func frameEntry(itemID string, atSec float64) map[string]any {
	return map[string]any{"itemId": itemID, "atSec": atSec}
}

// imageHandle is the clai handle of a pending image: the first HandleLength
// hex digits of sha256 of its bytes.
func imageHandle(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:models.HandleLength]
}

func TestSeriesRenderFramesTool_Order(t *testing.T) {
	t.Run("renderframes.callparts.2 three requests render in one call and return text then three images in the same order", func(t *testing.T) {
		unit := frameUnit(2)
		stills := []series.Still{
			{ItemID: "ep-1", AtSec: 12.5, JPEG: []byte("jpeg-one")},
			{ItemID: "ep-2", AtSec: 30, JPEG: []byte("jpeg-two")},
			{ItemID: "ep-1", AtSec: 90.25, JPEG: []byte("jpeg-three")},
		}
		renderer := &fakeFrameRenderer{stills: stills}
		tool, err := NewSeriesRenderFramesTool(unit, renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		parts, err := tool.CallParts(context.Background(), framesInputOf(
			frameEntry("ep-1", 12.5),
			frameEntry("ep-2", 30),
			frameEntry("ep-1", 90.25),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}

		if len(renderer.requests) != 1 {
			t.Fatalf("render calls: got %d, want 1", len(renderer.requests))
		}
		wantRequests := []series.FrameRequest{
			{ItemID: "ep-1", Path: "/media/test show/s01/ep-1.mkv", AtSec: 12.5},
			{ItemID: "ep-2", Path: "/media/test show/s01/ep-2.mkv", AtSec: 30},
			{ItemID: "ep-1", Path: "/media/test show/s01/ep-1.mkv", AtSec: 90.25},
		}
		if !reflect.DeepEqual(renderer.requests[0], wantRequests) {
			t.Fatalf("rendered requests: got %+v, want %+v", renderer.requests[0], wantRequests)
		}

		if len(parts) != 4 {
			t.Fatalf("parts: got %d, want 1 text plus 3 images", len(parts))
		}
		text, ok := parts[0].(models.TextPart)
		if !ok {
			t.Fatalf("part 0: got %T, want models.TextPart", parts[0])
		}
		last := -1
		for _, want := range []string{"ep-1 at 12.500s", "ep-2 at 30.000s", "ep-1 at 90.250s"} {
			at := strings.Index(text.Text, want)
			if at < 0 {
				t.Fatalf("text part %q does not name %q", text.Text, want)
			}
			if at <= last {
				t.Fatalf("text part %q names %q out of request order", text.Text, want)
			}
			last = at
		}
		for i, still := range stills {
			image, ok := parts[i+1].(models.ImagePart)
			if !ok {
				t.Fatalf("part %d: got %T, want models.ImagePart", i+1, parts[i+1])
			}
			if string(image.Data) != string(still.JPEG) {
				t.Fatalf("part %d bytes: got %q, want %q", i+1, image.Data, still.JPEG)
			}
		}
	})

	t.Run("renderframes.callparts.2 every image part carries the renderer's JPEG bytes with MIME image/jpeg", func(t *testing.T) {
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		parts, err := tool.CallParts(context.Background(), framesInputOf(
			frameEntry("ep-2", 4.5),
			frameEntry("ep-1", 8),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(parts) != 3 {
			t.Fatalf("parts: got %d, want 1 text plus 2 images", len(parts))
		}
		for i, itemID := range []string{"ep-2", "ep-1"} {
			image, ok := parts[i+1].(models.ImagePart)
			if !ok {
				t.Fatalf("part %d: got %T, want models.ImagePart", i+1, parts[i+1])
			}
			if image.MIME != "image/jpeg" {
				t.Fatalf("part %d MIME: got %q, want %q", i+1, image.MIME, "image/jpeg")
			}
			if image.Origin != models.OriginTool {
				t.Fatalf("part %d origin: got %q, want %q", i+1, image.Origin, models.OriginTool)
			}
			if string(image.Data) != string(frameBytes(itemID, renderer.requests[0][i].AtSec)) {
				t.Fatalf("part %d bytes: got %q, want the renderer's bytes", i+1, image.Data)
			}
		}
		if got := renderer.requests[0][0].AtSec; got != 4.5 {
			t.Fatalf("first atSec: got %v, want 4.5", got)
		}
	})
}

func TestSeriesRenderFramesTool_Refusals(t *testing.T) {
	seven := make([]map[string]any, 0, 7)
	for i := range 7 {
		seven = append(seven, frameEntry("ep-1", float64(i)))
	}
	cases := []struct {
		name string
		in   models.Input
		want []string
	}{
		{
			name: "renderframes.callparts.1 an item id outside the bound unit is refused naming the id",
			in:   framesInputOf(frameEntry("ep-9", 1)),
			want: []string{"ep-9"},
		},
		{
			name: "renderframes.callparts.1 a missing frames field is refused naming the field",
			in:   models.Input{},
			want: []string{"frames"},
		},
		{
			name: "renderframes.callparts.1 an empty frames list is refused naming the field",
			in:   models.Input{"frames": []any{}},
			want: []string{"frames"},
		},
		{
			name: "renderframes.callparts.1 a frames field that is not an array is refused naming the field",
			in:   models.Input{"frames": "ep-1 at 12"},
			want: []string{"frames"},
		},
		{
			name: "renderframes.callparts.1 an entry with itemId missing is refused naming the entry",
			in:   framesInputOf(map[string]any{"atSec": 1.0}),
			want: []string{"frames[0]", "itemId"},
		},
		{
			name: "renderframes.callparts.1 an entry with atSec missing is refused naming the entry",
			in:   framesInputOf(map[string]any{"itemId": "ep-1"}),
			want: []string{"frames[0]", "atSec"},
		},
		{
			name: "renderframes.callparts.1 an entry with a non-numeric atSec is refused naming the entry",
			in:   framesInputOf(map[string]any{"itemId": "ep-1", "atSec": "twelve seconds"}),
			want: []string{"frames[0]", "atSec"},
		},
		{
			name: "renderframes.callparts.1 an entry with a negative atSec is refused naming the entry",
			in:   framesInputOf(frameEntry("ep-1", -1)),
			want: []string{"frames[0]", "atSec"},
		},
		{
			name: "renderframes.callparts.1 more than six frames is refused naming the limit",
			in:   models.Input{"frames": seven},
			want: []string{"limit", "7", "6"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			renderer := &fakeFrameRenderer{}
			tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
			if err != nil {
				t.Fatalf("unexpected constructor error: %v", err)
			}

			parts, err := tool.CallParts(context.Background(), tc.in)
			if err == nil {
				t.Fatal("expected a refusal error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err.Error(), want)
				}
			}
			if parts != nil {
				t.Fatalf("parts: got %v, want none", parts)
			}
			if len(renderer.requests) != 0 {
				t.Fatalf("render calls: got %d, want 0", len(renderer.requests))
			}
		})
	}
}

func TestSeriesRenderFramesTool_PathBinding(t *testing.T) {
	t.Run("renderframes.callparts.1 the renderer receives the bound episode's path, never a path from the model", func(t *testing.T) {
		unit := frameUnit(2)
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(unit, renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		_, err = tool.CallParts(context.Background(), framesInputOf(map[string]any{
			"itemId": "ep-2",
			"path":   "/model/invented/episode.mkv",
			"atSec":  5.0,
		}))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(renderer.requests) != 1 || len(renderer.requests[0]) != 1 {
			t.Fatalf("rendered requests: got %+v, want one request", renderer.requests)
		}
		want := series.FrameRequest{ItemID: "ep-2", Path: "/media/test show/s01/ep-2.mkv", AtSec: 5.0}
		if got := renderer.requests[0][0]; !reflect.DeepEqual(got, want) {
			t.Fatalf("rendered request: got %+v, want %+v", got, want)
		}
	})

	t.Run("renderframes.callparts.1 a path in place of an item id is refused", func(t *testing.T) {
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		parts, err := tool.CallParts(context.Background(), framesInputOf(
			frameEntry("/media/test show/s01/ep-1.mkv", 5.0),
		))
		if err == nil {
			t.Fatal("expected a refusal error for a path in place of an item id")
		}
		if !strings.Contains(err.Error(), "/media/test show/s01/ep-1.mkv") {
			t.Fatalf("error: got %q, want it to name the rejected id", err.Error())
		}
		if parts != nil {
			t.Fatalf("parts: got %v, want none", parts)
		}
		if len(renderer.requests) != 0 {
			t.Fatalf("render calls: got %d, want 0", len(renderer.requests))
		}
	})
}

func TestSeriesRenderFramesTool_RendererFailure(t *testing.T) {
	t.Run("renderframes.callparts.1 a renderer failure returns the error unchanged and nil parts", func(t *testing.T) {
		failure := errors.New("ffmpeg exited 1")
		renderer := &fakeFrameRenderer{err: failure}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		in := framesInputOf(frameEntry("ep-1", 1), frameEntry("ep-2", 2))

		parts, err := tool.CallParts(context.Background(), in)
		if err != failure {
			t.Fatalf("CallParts error: got %v, want the renderer's error unchanged", err)
		}
		if parts != nil {
			t.Fatalf("parts: got %v, want nil", parts)
		}
		if len(renderer.requests) != 1 {
			t.Fatalf("render calls: got %d, want 1", len(renderer.requests))
		}

		body, err := tool.Call(in)
		if err != failure {
			t.Fatalf("Call error: got %v, want the renderer's error unchanged", err)
		}
		if body != "" {
			t.Fatalf("body: got %q, want no body", body)
		}
	})
}

func TestSeriesRenderFramesTool_NoOtherContent(t *testing.T) {
	t.Run("renderframes.callparts.3 a successful render returns only the text and image parts and writes no file", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		parts, err := tool.CallParts(context.Background(), framesInputOf(
			frameEntry("ep-1", 1),
			frameEntry("ep-2", 2),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(parts) != 3 {
			t.Fatalf("parts: got %d, want 1 text plus 2 images", len(parts))
		}
		if _, ok := parts[0].(models.TextPart); !ok {
			t.Fatalf("part 0: got %T, want models.TextPart", parts[0])
		}
		for i := 1; i < len(parts); i++ {
			if _, ok := parts[i].(models.ImagePart); !ok {
				t.Fatalf("part %d: got %T, want models.ImagePart", i, parts[i])
			}
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read working directory: %v", err)
		}
		if len(entries) != 0 {
			t.Fatalf("working directory holds %d entries, want none: %v", len(entries), entries)
		}
	})
}

func TestSeriesRenderFramesTool_Call(t *testing.T) {
	t.Run("renderframes.callparts.4 Call returns the described text of the same parts", func(t *testing.T) {
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		in := framesInputOf(frameEntry("ep-1", 1), frameEntry("ep-2", 2))

		parts, err := tool.CallParts(context.Background(), in)
		if err != nil {
			t.Fatalf("unexpected call parts error: %v", err)
		}
		body, err := tool.Call(in)
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}

		lines := make([]string, 0, len(parts))
		for i, part := range parts {
			image, isImage := part.(models.ImagePart)
			if !isImage {
				text, ok := part.(models.TextPart)
				if !ok {
					t.Fatalf("part %d: got %T, want a text or image part", i, part)
				}
				lines = append(lines, text.Text)
				continue
			}
			if strings.Contains(body, string(image.Data)) {
				t.Fatalf("Call returned the raw JPEG bytes as text: %q", body)
			}
			lines = append(lines, "[image "+imageHandle(image.Data)+"]")
		}
		if want := strings.Join(lines, "\n"); body != want {
			t.Fatalf("Call body: got %q, want %q", body, want)
		}
	})
}

func TestSeriesRenderFramesTool_Specification(t *testing.T) {
	t.Run("renderframes.specification.1 the schema names the tool and requires the frames array with itemId and atSec described", func(t *testing.T) {
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), &fakeFrameRenderer{})
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		spec := tool.Specification()
		if spec.Name != "series_render_frames" {
			t.Fatalf("name: got %q, want %q", spec.Name, "series_render_frames")
		}
		if spec.Inputs == nil {
			t.Fatal("inputs: got nil, want an input schema")
		}
		if spec.Inputs.Type != "object" {
			t.Fatalf("input type: got %q, want %q", spec.Inputs.Type, "object")
		}
		if !reflect.DeepEqual(spec.Inputs.Required, []string{"frames"}) {
			t.Fatalf("required: got %v, want [frames]", spec.Inputs.Required)
		}
		frames, ok := spec.Inputs.Properties["frames"]
		if !ok {
			t.Fatalf("properties: got %v, want a frames entry", spec.Inputs.Properties)
		}
		if frames.Type != "array" {
			t.Fatalf("frames type: got %q, want %q", frames.Type, "array")
		}
		if frames.Items == nil {
			t.Fatal("frames items: got nil, want the entry schema")
		}
		if frames.Items.Type != "object" {
			t.Fatalf("frames items type: got %q, want %q", frames.Items.Type, "object")
		}
		if !spec.Inputs.IsOk() {
			t.Fatalf("input schema: got %+v, want it valid", spec.Inputs)
		}
		for _, doc := range []string{frames.Description, frames.Items.Description} {
			for _, want := range []string{"itemId", "atSec", "required"} {
				if !strings.Contains(doc, want) {
					t.Errorf("description %q does not name %q", doc, want)
				}
			}
		}
		if !strings.Contains(frames.Description, "6") {
			t.Errorf("frames description %q does not name the 6-frame limit", frames.Description)
		}
	})
}

func TestNewSeriesRenderFramesTool_NilDeps(t *testing.T) {
	t.Run("newrenderframes.1 a nil renderer is an error", func(t *testing.T) {
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), nil)
		if err == nil {
			t.Fatal("expected a constructor error for a nil renderer")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newrenderframes.1 a unit with no episodes is an error", func(t *testing.T) {
		tool, err := NewSeriesRenderFramesTool(series.ScanUnit{ShowKey: "test show", Season: 1}, &fakeFrameRenderer{})
		if err == nil {
			t.Fatal("expected a constructor error for a unit with no episodes")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newrenderframes.1 a complete set of dependencies constructs the tool and CallParts does not panic", func(t *testing.T) {
		renderer := &fakeFrameRenderer{}
		tool, err := NewSeriesRenderFramesTool(frameUnit(2), renderer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		if tool == nil {
			t.Fatal("tool: got nil, want the bound tool")
		}
		if _, err := tool.CallParts(context.Background(), framesInputOf(frameEntry("ep-1", 1))); err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
	})
}
