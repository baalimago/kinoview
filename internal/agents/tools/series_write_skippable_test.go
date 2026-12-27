package tools

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

// The skipper runtime wires the tool as a clai tool.
var _ models.LLMTool = (*seriesWriteSkippableTool)(nil)

// writeCall is one recorded SetSkippable call.
type writeCall struct {
	ids     []string
	entries map[string][]model.SkippableSegment
}

// fakeSkippableWriter records every SetSkippable call and keeps the set the
// contract describes: on success each id of ids holds its listed segments, or
// none when the id is missing from entries; on a canned error the stored set is
// left untouched.
type fakeSkippableWriter struct {
	err    error
	calls  []writeCall
	stored map[string][]model.SkippableSegment
}

func (w *fakeSkippableWriter) SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error {
	w.calls = append(w.calls, writeCall{
		ids:     append([]string(nil), ids...),
		entries: copySkippableEntries(entries),
	})
	if w.err != nil {
		return w.err
	}
	if w.stored == nil {
		w.stored = map[string][]model.SkippableSegment{}
	}
	for _, id := range ids {
		w.stored[id] = copySkippableSegments(entries[id])
	}
	return nil
}

// copySkippableEntries copies a recorded entry map. (writeskippable.call.2)
func copySkippableEntries(entries map[string][]model.SkippableSegment) map[string][]model.SkippableSegment {
	copied := make(map[string][]model.SkippableSegment, len(entries))
	for id, segments := range entries {
		copied[id] = copySkippableSegments(segments)
	}
	return copied
}

// copySkippableSegments copies one segment list, keeping an empty list empty
// rather than nil.
func copySkippableSegments(segments []model.SkippableSegment) []model.SkippableSegment {
	return append(make([]model.SkippableSegment, 0, len(segments)), segments...)
}

// writeSkippableInput builds the tool input for the given episode entries over
// the scan unit frameUnit builds.
func writeSkippableInput(entries ...map[string]any) models.Input {
	if entries == nil {
		entries = []map[string]any{}
	}
	return models.Input{"episodes": entries}
}

// writeEpisodeEntry is one {itemId, segments} entry the model sends.
func writeEpisodeEntry(itemID string, segments ...map[string]any) map[string]any {
	if segments == nil {
		segments = []map[string]any{}
	}
	return map[string]any{"itemId": itemID, "segments": segments}
}

// writeSegmentEntry is one {startSec, endSec, kind} segment the model sends.
func writeSegmentEntry(startSec, endSec float64, kind any) map[string]any {
	return map[string]any{"startSec": startSec, "endSec": endSec, "kind": kind}
}

func TestSeriesWriteSkippableTool_WritesSet(t *testing.T) {
	t.Run("writeskippable.call.2 two listed episodes and one unlisted write in one call with all three ids", func(t *testing.T) {
		unit := frameUnit(3)
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(unit, writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(writeSkippableInput(
			writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "recap")),
			writeEpisodeEntry("ep-2",
				writeSegmentEntry(13, 74.5, "intro"),
				writeSegmentEntry(2600, 2660, "credits"),
			),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}

		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want exactly 1 for the whole unit", len(writer.calls))
		}
		call := writer.calls[0]
		wantIDs := []string{"ep-1", "ep-2", "ep-3"}
		if !reflect.DeepEqual(call.ids, wantIDs) {
			t.Fatalf("ids: got %v, want every episode id of the unit %v", call.ids, wantIDs)
		}
		wantEntries := map[string][]model.SkippableSegment{
			"ep-1": {{StartSec: 0, EndSec: 45, Kind: model.SkippableRecap}},
			"ep-2": {
				{StartSec: 13, EndSec: 74.5, Kind: model.SkippableIntro},
				{StartSec: 2600, EndSec: 2660, Kind: model.SkippableCredits},
			},
		}
		if !reflect.DeepEqual(call.entries, wantEntries) {
			t.Fatalf("entries: got %+v, want only the listed episodes %+v", call.entries, wantEntries)
		}
		if _, listed := call.entries["ep-3"]; listed {
			t.Fatalf("entries: ep-3 is listed, want the unlisted episode cleared by omission")
		}
		if len(writer.stored["ep-3"]) != 0 {
			t.Fatalf("stored ep-3: got %v, want the unlisted episode cleared", writer.stored["ep-3"])
		}
		if !reflect.DeepEqual(writer.stored["ep-2"], wantEntries["ep-2"]) {
			t.Fatalf("stored ep-2: got %+v, want %+v", writer.stored["ep-2"], wantEntries["ep-2"])
		}
		if body != `{"written":2,"cleared":1}` {
			t.Fatalf("body: got %q, want %q", body, `{"written":2,"cleared":1}`)
		}
	})

	t.Run("writeskippable.call.2 every one of the six kinds passes through in the given segment order", func(t *testing.T) {
		unit := frameUnit(2)
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(unit, writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		_, err = tool.Call(writeSkippableInput(
			writeEpisodeEntry("ep-1",
				writeSegmentEntry(0, 30, "recap"),
				writeSegmentEntry(30, 75, "intro"),
				writeSegmentEntry(200, 230, "other"),
			),
			writeEpisodeEntry("ep-2",
				writeSegmentEntry(10, 25, "preview"),
				writeSegmentEntry(60, 65, "bumper"),
				writeSegmentEntry(2600, 2670, "credits"),
			),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want 1", len(writer.calls))
		}
		wantEntries := map[string][]model.SkippableSegment{
			"ep-1": {
				{StartSec: 0, EndSec: 30, Kind: model.SkippableRecap},
				{StartSec: 30, EndSec: 75, Kind: model.SkippableIntro},
				{StartSec: 200, EndSec: 230, Kind: model.SkippableOther},
			},
			"ep-2": {
				{StartSec: 10, EndSec: 25, Kind: model.SkippablePreview},
				{StartSec: 60, EndSec: 65, Kind: model.SkippableBumper},
				{StartSec: 2600, EndSec: 2670, Kind: model.SkippableCredits},
			},
		}
		if !reflect.DeepEqual(writer.calls[0].entries, wantEntries) {
			t.Fatalf("entries: got %+v, want %+v", writer.calls[0].entries, wantEntries)
		}
	})

	t.Run("writeskippable.call.3 the body counts the written and cleared episodes and nothing else", func(t *testing.T) {
		unit := frameUnit(3)
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(unit, writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(writeSkippableInput(
			writeEpisodeEntry("ep-3", writeSegmentEntry(5, 9, "intro")),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if body != `{"written":1,"cleared":2}` {
			t.Fatalf("body: got %q, want %q", body, `{"written":1,"cleared":2}`)
		}
	})
}

func TestSeriesWriteSkippableTool_Refusals(t *testing.T) {
	cases := []struct {
		name string
		in   models.Input
		want []string
	}{
		{
			name: "writeskippable.call.1 an item id outside the bound unit is refused naming the id",
			in:   writeSkippableInput(writeEpisodeEntry("ep-9", writeSegmentEntry(0, 45, "recap"))),
			want: []string{"episodes[0]", "ep-9"},
		},
		{
			name: "writeskippable.call.1 the same item id listed twice is refused naming the id",
			in: writeSkippableInput(
				writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "recap")),
				writeEpisodeEntry("ep-1", writeSegmentEntry(10, 20, "intro")),
			),
			want: []string{"episodes[1]", "ep-1", "more than once"},
		},
		{
			name: "writeskippable.call.1 an unknown kind is refused naming the kind",
			in:   writeSkippableInput(writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "ad"))),
			want: []string{"ep-1", "ad"},
		},
		{
			name: "writeskippable.call.1 a segment starting before zero is refused naming the episode",
			in:   writeSkippableInput(writeEpisodeEntry("ep-1", writeSegmentEntry(-1, 45, "recap"))),
			want: []string{"ep-1", "startSec", "must be >= 0"},
		},
		{
			name: "writeskippable.call.1 an endSec under its startSec is refused naming the episode",
			in:   writeSkippableInput(writeEpisodeEntry("ep-1", writeSegmentEntry(30, 20, "recap"))),
			want: []string{"ep-1", "endSec", "20", "startSec", "30"},
		},
		{
			name: "writeskippable.call.1 a zero-length segment is refused naming the episode",
			in:   writeSkippableInput(writeEpisodeEntry("ep-1", writeSegmentEntry(30, 30, "recap"))),
			want: []string{"ep-1", "endSec", "must be greater than"},
		},
		{
			name: "writeskippable.call.1 an entry without segments is refused naming the episode and the field",
			in:   writeSkippableInput(map[string]any{"itemId": "ep-1"}),
			want: []string{"episodes[0]", "ep-1", "segments"},
		},
		{
			name: "writeskippable.call.1 an entry whose segments is not a list is refused naming the field",
			in:   writeSkippableInput(map[string]any{"itemId": "ep-1", "segments": "0-45 recap"}),
			want: []string{"episodes[0]", "ep-1", "segments"},
		},
		{
			name: "writeskippable.call.1 an entry whose segments is null is refused naming the field",
			in:   writeSkippableInput(map[string]any{"itemId": "ep-1", "segments": nil}),
			want: []string{"episodes[0]", "ep-1", "segments"},
		},
		{
			name: "writeskippable.call.1 a segment that is not an object is refused naming the segment",
			in:   writeSkippableInput(map[string]any{"itemId": "ep-1", "segments": []any{"0-45 recap"}}),
			want: []string{"episodes[0]", "ep-1", "segments[0]"},
		},
		{
			name: "writeskippable.call.1 a segment without a kind is refused naming the field",
			in: writeSkippableInput(writeEpisodeEntry("ep-1", map[string]any{
				"startSec": 0.0, "endSec": 45.0,
			})),
			want: []string{"episodes[0]", "ep-1", "kind"},
		},
		{
			name: "writeskippable.call.1 a non-string kind is refused naming the field",
			in:   writeSkippableInput(writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, 3))),
			want: []string{"episodes[0]", "ep-1", "kind"},
		},
		{
			name: "writeskippable.call.1 a segment without a startSec is refused naming the field",
			in: writeSkippableInput(writeEpisodeEntry("ep-1", map[string]any{
				"endSec": 45.0, "kind": "recap",
			})),
			want: []string{"episodes[0]", "ep-1", "startSec"},
		},
		{
			name: "writeskippable.call.1 a non-numeric endSec is refused naming the field",
			in: writeSkippableInput(writeEpisodeEntry("ep-1", map[string]any{
				"startSec": 0.0, "endSec": "forty-five", "kind": "recap",
			})),
			want: []string{"episodes[0]", "ep-1", "endSec"},
		},
		{
			name: "writeskippable.call.1 an episodes field that is not a list is refused naming the field",
			in:   models.Input{"episodes": "ep-1"},
			want: []string{"episodes"},
		},
		{
			name: "writeskippable.call.1 an episodes field that is an object is refused naming the field",
			in:   models.Input{"episodes": map[string]any{"itemId": "ep-1"}},
			want: []string{"episodes"},
		},
		{
			name: "writeskippable.call.1 a null episodes field is refused naming the field",
			in:   models.Input{"episodes": nil},
			want: []string{"episodes"},
		},
		{
			name: "writeskippable.call.1 an episode entry that is not an object is refused naming the entry",
			in:   models.Input{"episodes": []any{"ep-1"}},
			want: []string{"episodes[0]"},
		},
		{
			name: "writeskippable.call.1 an entry without an itemId is refused naming the entry",
			in:   writeSkippableInput(map[string]any{"segments": []any{}}),
			want: []string{"episodes[0]", "itemId"},
		},
		{
			name: "writeskippable.call.1 a non-string itemId is refused naming the entry",
			in:   writeSkippableInput(map[string]any{"itemId": 3, "segments": []any{}}),
			want: []string{"episodes[0]", "itemId"},
		},
		{
			name: "writeskippable.call.1 a valid entry before an invalid one is not written",
			in: writeSkippableInput(
				writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "recap")),
				writeEpisodeEntry("ep-2", writeSegmentEntry(10, 5, "intro")),
			),
			want: []string{"episodes[1]", "ep-2", "endSec"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writer := &fakeSkippableWriter{}
			tool, err := NewSeriesWriteSkippableTool(frameUnit(3), writer)
			if err != nil {
				t.Fatalf("unexpected constructor error: %v", err)
			}

			body, err := tool.Call(tc.in)
			if err == nil {
				t.Fatal("expected a refusal error")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not name %q", err.Error(), want)
				}
			}
			if body != "" {
				t.Fatalf("body: got %q, want no body", body)
			}
			if len(writer.calls) != 0 {
				t.Fatalf("writer calls: got %d, want 0", len(writer.calls))
			}
			if writer.stored != nil {
				t.Fatalf("stored set: got %+v, want nothing changed", writer.stored)
			}
		})
	}
}

func TestSeriesWriteSkippableTool_WriterError(t *testing.T) {
	t.Run("writeskippable.call.4 a writer error is returned unchanged with no body and nothing changed", func(t *testing.T) {
		failure := errors.New("set skippable: disk full")
		writer := &fakeSkippableWriter{err: failure}
		tool, err := NewSeriesWriteSkippableTool(frameUnit(3), writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		in := writeSkippableInput(
			writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "recap")),
			writeEpisodeEntry("ep-2", writeSegmentEntry(13, 74, "intro")),
		)

		body, err := tool.Call(in)
		if err != failure {
			t.Fatalf("call error: got %v, want the writer's error unchanged", err)
		}
		if body != "" {
			t.Fatalf("body: got %q, want no body after a failed write", body)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want the one refused call", len(writer.calls))
		}
		if writer.stored != nil {
			t.Fatalf("stored set: got %+v, want nothing changed", writer.stored)
		}
		if err.Error() != failure.Error() {
			t.Fatalf("error text: got %q, want %q", err.Error(), failure.Error())
		}
	})
}

func TestSeriesWriteSkippableTool_ClearsAll(t *testing.T) {
	t.Run("writeskippable.call.5 an empty episodes list clears every episode of the unit", func(t *testing.T) {
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(frameUnit(3), writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(writeSkippableInput())
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want 1", len(writer.calls))
		}
		if len(writer.stored) != 3 {
			t.Fatalf("stored set: got %+v, want all three episodes cleared", writer.stored)
		}
		for _, id := range []string{"ep-1", "ep-2", "ep-3"} {
			if len(writer.stored[id]) != 0 {
				t.Errorf("stored %s: got %v, want cleared", id, writer.stored[id])
			}
		}
		if body != `{"written":0,"cleared":3}` {
			t.Fatalf("body: got %q, want %q", body, `{"written":0,"cleared":3}`)
		}
	})

	t.Run("writeskippable.call.5 an absent episodes field clears every episode of the unit", func(t *testing.T) {
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(frameUnit(3), writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want 1", len(writer.calls))
		}
		wantIDs := []string{"ep-1", "ep-2", "ep-3"}
		if !reflect.DeepEqual(writer.calls[0].ids, wantIDs) {
			t.Fatalf("ids: got %v, want every episode id of the unit %v", writer.calls[0].ids, wantIDs)
		}
		if len(writer.calls[0].entries) != 0 {
			t.Fatalf("entries: got %+v, want none", writer.calls[0].entries)
		}
		for _, id := range wantIDs {
			if len(writer.stored[id]) != 0 {
				t.Errorf("stored %s: got %v, want cleared", id, writer.stored[id])
			}
		}
		if body != `{"written":0,"cleared":3}` {
			t.Fatalf("body: got %q, want %q", body, `{"written":0,"cleared":3}`)
		}
	})
}

func TestSeriesWriteSkippableTool_NoOtherWork(t *testing.T) {
	t.Run("writeskippable.call.6 the tool holds only the bound unit and the writer, so no scan or render exists to call", func(t *testing.T) {
		kind := reflect.TypeFor[seriesWriteSkippableTool]()
		if kind.NumField() != 2 {
			t.Fatalf("fields: got %d, want the bound unit and the writer only", kind.NumField())
		}
		wantFields := []struct {
			name string
			typ  reflect.Type
		}{
			{name: "unit", typ: reflect.TypeFor[series.ScanUnit]()},
			{name: "writer", typ: reflect.TypeFor[agents.SkippableWriter]()},
		}
		for i, want := range wantFields {
			field := kind.Field(i)
			if field.Name != want.name {
				t.Fatalf("field %d: got %q, want %q", i, field.Name, want.name)
			}
			if field.Type != want.typ {
				t.Fatalf("field %q type: got %v, want %v", field.Name, field.Type, want.typ)
			}
		}
	})

	t.Run("writeskippable.call.6 a write writes the body and no file or other evidence", func(t *testing.T) {
		dir := t.TempDir()
		t.Chdir(dir)
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(frameUnit(2), writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(writeSkippableInput(
			writeEpisodeEntry("ep-1", writeSegmentEntry(0, 45, "recap")),
		))
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if body != `{"written":1,"cleared":1}` {
			t.Fatalf("body: got %q, want %q", body, `{"written":1,"cleared":1}`)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want 1", len(writer.calls))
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

func TestSeriesWriteSkippableTool_Specification(t *testing.T) {
	t.Run("writeskippable.specification.1 the schema names the tool, requires episodes and names all six kinds", func(t *testing.T) {
		tool, err := NewSeriesWriteSkippableTool(frameUnit(3), &fakeSkippableWriter{})
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		spec := tool.Specification()
		if spec.Name != "series_write_skippable" {
			t.Fatalf("name: got %q, want %q", spec.Name, "series_write_skippable")
		}
		if spec.Inputs == nil {
			t.Fatal("inputs: got nil, want an input schema")
		}
		if spec.Inputs.Type != "object" {
			t.Fatalf("input type: got %q, want %q", spec.Inputs.Type, "object")
		}
		if !reflect.DeepEqual(spec.Inputs.Required, []string{"episodes"}) {
			t.Fatalf("required: got %v, want [episodes]", spec.Inputs.Required)
		}
		episodes, ok := spec.Inputs.Properties["episodes"]
		if !ok {
			t.Fatalf("properties: got %v, want an episodes entry", spec.Inputs.Properties)
		}
		if episodes.Type != "array" {
			t.Fatalf("episodes type: got %q, want %q", episodes.Type, "array")
		}
		if episodes.Items == nil {
			t.Fatal("episodes items: got nil, want the entry schema")
		}
		if episodes.Items.Type != "object" {
			t.Fatalf("episodes items type: got %q, want %q", episodes.Items.Type, "object")
		}
		if !spec.Inputs.IsOk() {
			t.Fatalf("input schema: got %+v, want it valid", spec.Inputs)
		}
		kinds := []string{"recap", "intro", "credits", "preview", "bumper", "other"}
		docs := []struct {
			name string
			text string
			want []string
		}{
			{
				name: "tool description",
				text: spec.Description,
				want: append([]string{"cleared", "segments"}, kinds...),
			},
			{
				name: "episodes description",
				text: episodes.Description,
				want: append([]string{"itemId", "segments", "startSec", "endSec", "kind", "required", "cleared"}, kinds...),
			},
			{
				name: "episodes items description",
				text: episodes.Items.Description,
				want: append([]string{"itemId", "segments", "startSec", "endSec", "kind", "required"}, kinds...),
			},
		}
		for _, doc := range docs {
			for _, want := range doc.want {
				if !strings.Contains(doc.text, want) {
					t.Errorf("%s %q does not name %q", doc.name, doc.text, want)
				}
			}
		}
	})
}

func TestNewSeriesWriteSkippableTool_NilDeps(t *testing.T) {
	t.Run("newwriteskippable.1 a nil writer is an error", func(t *testing.T) {
		tool, err := NewSeriesWriteSkippableTool(frameUnit(3), nil)
		if err == nil {
			t.Fatal("expected a constructor error for a nil writer")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newwriteskippable.1 a unit with no episodes is an error", func(t *testing.T) {
		tool, err := NewSeriesWriteSkippableTool(
			series.ScanUnit{ShowKey: "test show", Season: 1}, &fakeSkippableWriter{})
		if err == nil {
			t.Fatal("expected a constructor error for a unit with no episodes")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newwriteskippable.1 a nil writer and an empty unit is an error", func(t *testing.T) {
		tool, err := NewSeriesWriteSkippableTool(series.ScanUnit{}, nil)
		if err == nil {
			t.Fatal("expected a constructor error for a nil writer and an empty unit")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newwriteskippable.1 a complete set of dependencies constructs the tool and Call does not panic", func(t *testing.T) {
		writer := &fakeSkippableWriter{}
		tool, err := NewSeriesWriteSkippableTool(frameUnit(2), writer)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		if tool == nil {
			t.Fatal("tool: got nil, want the bound tool")
		}
		if _, err := tool.Call(models.Input{}); err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if len(writer.calls) != 1 {
			t.Fatalf("writer calls: got %d, want 1", len(writer.calls))
		}
	})
}
