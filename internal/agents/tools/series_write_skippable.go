package tools

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesWriteSkippableTool struct {
	unit   series.ScanUnit
	writer agents.SkippableWriter
}

// NewSeriesWriteSkippableTool returns the tool bound to one scan unit.
//
//	(newwriteskippable.1) A unit with no episodes or a nil writer is an error.
//	(E1)
func NewSeriesWriteSkippableTool(unit series.ScanUnit, writer agents.SkippableWriter) (*seriesWriteSkippableTool, error) {
	if len(unit.Episodes) == 0 {
		return nil, fmt.Errorf("series write skippable: scan unit %q has no episodes", unit.ShowKey)
	}
	if writer == nil {
		return nil, fmt.Errorf("series write skippable: skippable writer must not be nil")
	}
	return &seriesWriteSkippableTool{unit: unit, writer: writer}, nil
}

// Specification describes the tool to the model.
//
//	(writeskippable.specification.1) The name is exactly "series_write_skippable";
//	the input is an object with one required array `episodes` of
//	{itemId, segments:[{startSec, endSec, kind}]}, where kind is one of the six
//	kinds and an episode the model does not list is cleared. (E1, K1)
func (t *seriesWriteSkippableTool) Specification() models.Specification {
	kinds := kindListText()
	return models.Specification{
		Name: "series_write_skippable",
		Description: fmt.Sprintf(
			"Replace the whole skippable annotation set of the bound season in one call. List every episode you annotated with all of its segments in each episode's segments array; any episode of the season you do not list is cleared. Kinds are one of: %s.",
			kinds),
		Inputs: &models.InputSchema{
			Type:     "object",
			Required: []string{episodesFieldName},
			Properties: map[string]models.ParameterObject{
				episodesFieldName: {
					Type: "array",
					Description: fmt.Sprintf(
						`The complete annotation set of the bound season: an array of objects, each with both "itemId" (the id of an episode of the bound season, listed at most once) and "segments" (that episode's complete segment list, [] for none); an episode of the season left out of the array is cleared. Each segment is an object with "startSec" and "endSec" (finite numbers of seconds, 0 <= startSec < endSec) and "kind" (one of: %s); all three are required.`,
						kinds),
					Items: &models.ParameterObject{
						Type: "object",
						Description: fmt.Sprintf(
							`One annotated episode: "itemId" (string, the id of an episode of the bound season, listed once) and "segments" (array, that episode's complete segment list); both are required. Each segment is an object with "startSec" and "endSec" (finite numbers of seconds, 0 <= startSec < endSec) and "kind" (one of: %s); all three are required.`,
							kinds),
					},
				},
			},
		},
	}
}

// Call replaces the whole scan-unit annotation set.
//
//	(writeskippable.call.1) input.episodes is the complete set for the bound
//	unit: every itemId must be an episode of the unit and appear at most once,
//	every kind must be one of the six kinds, and every entry is validated
//	before any change. An item id outside the unit, a duplicate id, an unknown
//	kind or a malformed entry is refused with an error. (E1, K1)
//	(writeskippable.call.2) An accepted write calls SkippableWriter.SetSkippable
//	once with every episode id of the unit and only the listed entries, so a
//	listed episode is set and an unlisted episode of the unit is cleared.
//	(E2, R3)
//	(writeskippable.call.3) An accepted write returns {"written":n,"cleared":m}
//	and is the only outcome that lets an analysis succeed. (E2)
//	(writeskippable.call.4) A refused or failed write returns the error and
//	changes nothing: no segment of the unit is left half-written by this tool.
//	(R3)
//	(writeskippable.call.5) An empty `episodes` list is a valid write that
//	clears the whole scan unit. (R3, E2)
//	(writeskippable.call.6) The tool does not fingerprint, scan or render: it
//	writes what it is given. (E6)
func (t *seriesWriteSkippableTool) Call(input models.Input) (string, error) {
	entries, err := episodesInput(input)
	if err != nil {
		return "", err
	}
	writes, err := t.episodeWrites(entries)
	if err != nil {
		return "", err
	}
	if err := t.write(writes); err != nil {
		return "", err
	}
	return encodeWriteCounts(len(writes), len(t.unit.Episodes)-len(writes))
}

// episodesFieldName is the one input field the model fills: the complete
// annotation set of the bound scan unit.
// (writeskippable.specification.1)
const episodesFieldName = "episodes"

// segmentsFieldName is the field an episode entry lists its segments under.
// (writeskippable.specification.1)
const segmentsFieldName = "segments"

// episodeWrite is one validated episode entry: the episode of the bound unit
// the model listed and the complete segment list it gave.
// (writeskippable.call.1)
type episodeWrite struct {
	itemID   string
	segments []model.SkippableSegment
}

// writeCounts is the tool body: how many episodes were listed and how many of
// the bound unit were cleared by omission. (writeskippable.call.3)
type writeCounts struct {
	Written int `json:"written"`
	Cleared int `json:"cleared"`
}

// episodesInput returns the entries of input.episodes: an absent field is the
// empty list that clears the whole unit, and a present field must be an array
// of objects. Every element is decoded into the plain object the model sent,
// so the per-entry checks see the JSON the model produced.
//
//	(writeskippable.call.1) (writeskippable.call.5)
func episodesInput(input models.Input) ([]map[string]any, error) {
	value, ok := input[episodesFieldName]
	if !ok {
		return nil, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("series write skippable: %q: %w", episodesFieldName, err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf("series write skippable: %q: %w", episodesFieldName, err)
	}
	listed, ok := decoded.([]any)
	if !ok {
		return nil, fmt.Errorf(
			"series write skippable: %q must be an array of {itemId, segments} objects, got %s",
			episodesFieldName, raw)
	}
	entries := make([]map[string]any, 0, len(listed))
	for index, item := range listed {
		entry, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf(
				"series write skippable: episodes[%d] must be an object with itemId and segments, got %v",
				index, item)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// episodeWrites validates every entry and binds it to the episode of the bound
// unit it names. Nothing is written until every entry has been checked, so a
// refused entry never leaves a written subset behind.
//
//	(writeskippable.call.1) (writeskippable.call.4)
func (t *seriesWriteSkippableTool) episodeWrites(entries []map[string]any) ([]episodeWrite, error) {
	seen := make(map[string]struct{}, len(entries))
	writes := make([]episodeWrite, 0, len(entries))
	for index, entry := range entries {
		write, err := t.episodeWrite(index, entry, seen)
		if err != nil {
			return nil, err
		}
		seen[write.itemID] = struct{}{}
		writes = append(writes, write)
	}
	return writes, nil
}

// episodeWrite validates one entry: an episode of the bound unit, listed once,
// with a complete segment list.
//
//	(writeskippable.call.1) (E1)
func (t *seriesWriteSkippableTool) episodeWrite(index int, entry map[string]any, seen map[string]struct{}) (episodeWrite, error) {
	itemID, ok := stringField(entry, "itemId")
	if !ok || itemID == "" {
		return episodeWrite{}, fmt.Errorf(
			"series write skippable: episodes[%d]: itemId must be a non-empty string", index)
	}
	if _, ok := t.episode(itemID); !ok {
		return episodeWrite{}, fmt.Errorf(
			"series write skippable: episodes[%d]: item id %q is not an episode of %q season %d",
			index, itemID, t.unit.ShowName, t.unit.Season)
	}
	if _, duplicate := seen[itemID]; duplicate {
		return episodeWrite{}, fmt.Errorf(
			"series write skippable: episodes[%d]: item id %q is listed more than once", index, itemID)
	}
	segments, err := segmentsField(index, itemID, entry)
	if err != nil {
		return episodeWrite{}, err
	}
	return episodeWrite{itemID: itemID, segments: segments}, nil
}

// episode returns the episode of the bound unit with id. (E1)
func (t *seriesWriteSkippableTool) episode(id string) (series.Episode, bool) {
	for _, episode := range t.unit.Episodes {
		if episode.ID == id {
			return episode, true
		}
	}
	return series.Episode{}, false
}

// segmentsField reads one entry's complete segment list: a required array of
// {startSec, endSec, kind} objects, [] for an episode with no segments.
//
//	(writeskippable.call.1) (K1)
func segmentsField(index int, itemID string, entry map[string]any) ([]model.SkippableSegment, error) {
	value, ok := entry[segmentsFieldName]
	if !ok {
		return nil, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): %q is required: list the episode's segments, or [] for none",
			index, itemID, segmentsFieldName)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): %q: %w", index, itemID, segmentsFieldName, err)
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): %q: %w", index, itemID, segmentsFieldName, err)
	}
	listed, ok := decoded.([]any)
	if !ok {
		return nil, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): %q must be an array of {startSec, endSec, kind} objects, got %s",
			index, itemID, segmentsFieldName, raw)
	}
	segments := make([]model.SkippableSegment, 0, len(listed))
	for at, item := range listed {
		segment, err := segmentEntry(index, itemID, at, item)
		if err != nil {
			return nil, err
		}
		segments = append(segments, segment)
	}
	return segments, nil
}

// segmentEntry validates one segment: a finite interval with
// 0 <= startSec < endSec and one of the six kinds. (writeskippable.call.1) (K1)
func segmentEntry(index int, itemID string, at int, item any) (model.SkippableSegment, error) {
	entry, ok := item.(map[string]any)
	if !ok {
		return model.SkippableSegment{}, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d] must be an object with startSec, endSec and kind, got %v",
			index, itemID, at, item)
	}
	startSec, err := secondsField(index, itemID, at, entry, "startSec")
	if err != nil {
		return model.SkippableSegment{}, err
	}
	endSec, err := secondsField(index, itemID, at, entry, "endSec")
	if err != nil {
		return model.SkippableSegment{}, err
	}
	kind, err := kindField(index, itemID, at, entry)
	if err != nil {
		return model.SkippableSegment{}, err
	}
	if startSec < 0 {
		return model.SkippableSegment{}, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: startSec must be >= 0, got %v",
			index, itemID, at, startSec)
	}
	if endSec <= startSec {
		return model.SkippableSegment{}, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: endSec %v must be greater than startSec %v",
			index, itemID, at, endSec, startSec)
	}
	return model.SkippableSegment{StartSec: startSec, EndSec: endSec, Kind: kind}, nil
}

// secondsField reads one segment's start or end: a finite number of seconds.
// (writeskippable.call.1) (K1)
func secondsField(index int, itemID string, at int, entry map[string]any, name string) (float64, error) {
	value, ok := entry[name]
	if !ok {
		return 0, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: %s is required",
			index, itemID, at, name)
	}
	seconds, ok := value.(float64)
	if !ok {
		return 0, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: %s must be a number of seconds, got %v",
			index, itemID, at, name, value)
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return 0, fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: %s must be finite, got %v",
			index, itemID, at, name, seconds)
	}
	return seconds, nil
}

// kindField reads one segment's kind: a required string, one of the six kinds.
// (writeskippable.call.1) (K1)
func kindField(index int, itemID string, at int, entry map[string]any) (model.SkippableKind, error) {
	value, ok := entry["kind"]
	if !ok {
		return "", fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: kind is required: one of %s",
			index, itemID, at, kindListText())
	}
	text, ok := value.(string)
	if !ok {
		return "", fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: kind must be a string, one of %s, got %v",
			index, itemID, at, kindListText(), value)
	}
	kind := model.SkippableKind(text)
	if !isSkippableKind(kind) {
		return "", fmt.Errorf(
			"series write skippable: episodes[%d] (%s): segments[%d]: unknown kind %q: one of %s",
			index, itemID, at, text, kindListText())
	}
	return kind, nil
}

// skippableKinds is the closed set of segment kinds the model may assign. (K1)
func skippableKinds() []model.SkippableKind {
	return []model.SkippableKind{
		model.SkippableRecap,
		model.SkippableIntro,
		model.SkippableCredits,
		model.SkippablePreview,
		model.SkippableBumper,
		model.SkippableOther,
	}
}

// kindListText names the six kinds in one clause, for the schema and the
// errors. (K1)
func kindListText() string {
	kinds := skippableKinds()
	names := make([]string, 0, len(kinds))
	for _, kind := range kinds {
		names = append(names, string(kind))
	}
	return strings.Join(names, ", ")
}

// isSkippableKind reports whether kind is one of the six. (K1)
func isSkippableKind(kind model.SkippableKind) bool {
	return slices.Contains(skippableKinds(), kind)
}

// write replaces the whole scan-unit set: one SetSkippable call carrying every
// episode id of the bound unit and only the listed entries, so a listed
// episode is set and an unlisted one is cleared. A writer error is returned
// unchanged and the tool writes nothing else.
//
//	(writeskippable.call.2) (writeskippable.call.4)
func (t *seriesWriteSkippableTool) write(writes []episodeWrite) error {
	ids := make([]string, 0, len(t.unit.Episodes))
	for _, episode := range t.unit.Episodes {
		ids = append(ids, episode.ID)
	}
	entries := make(map[string][]model.SkippableSegment, len(writes))
	for _, write := range writes {
		entries[write.itemID] = write.segments
	}
	return t.writer.SetSkippable(ids, entries)
}

// encodeWriteCounts renders the tool body: how many episodes were listed and
// how many were cleared by omission.
//
//	(writeskippable.call.3)
func encodeWriteCounts(written, cleared int) (string, error) {
	body, err := json.Marshal(writeCounts{Written: written, Cleared: cleared})
	if err != nil {
		return "", fmt.Errorf("series write skippable: encode counts: %w", err)
	}
	return string(body), nil
}
