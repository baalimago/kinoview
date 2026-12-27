package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesRenderFramesTool struct {
	unit   series.ScanUnit
	render series.FrameRenderer
}

// NewSeriesRenderFramesTool returns the tool bound to one scan unit.
//
//	(newrenderframes.1) A unit with no episodes or a nil renderer is an error.
//	(E1)
func NewSeriesRenderFramesTool(unit series.ScanUnit, render series.FrameRenderer) (*seriesRenderFramesTool, error) {
	if len(unit.Episodes) == 0 {
		return nil, fmt.Errorf("series render frames: scan unit %q has no episodes", unit.ShowKey)
	}
	if render == nil {
		return nil, fmt.Errorf("series render frames: frame renderer must not be nil")
	}
	return &seriesRenderFramesTool{unit: unit, render: render}, nil
}

// Specification describes the tool to the model.
//
//	(renderframes.specification.1) The name is exactly
//	"series_render_frames"; the input is an object with one required array
//	`frames` of {itemId, atSec}, at most MaxFramesPerRender entries. (E1, S5)
func (t *seriesRenderFramesTool) Specification() models.Specification {
	limit := maxFramesPerRender()
	return models.Specification{
		Name: "series_render_frames",
		Description: fmt.Sprintf(
			"Render stills at the times you nominate from the episodes of the bound season and return them as images you can see. At most %d frames per call.", limit),
		Inputs: &models.InputSchema{
			Type:     "object",
			Required: []string{framesFieldName},
			Properties: map[string]models.ParameterObject{
				framesFieldName: {
					Type: "array",
					Description: fmt.Sprintf(
						`Frames to render, in request order, at most %d entries: an array of objects, each with both "itemId" (the id of an episode of the bound season) and "atSec" (the absolute media time in seconds, a finite number >= 0); both fields are required.`, limit),
					Items: &models.ParameterObject{
						Type:        "object",
						Description: `One frame: "itemId" (string, the id of an episode of the bound season) and "atSec" (number, the absolute media time in seconds, finite and >= 0); both are required.`,
					},
				},
			},
		},
	}
}

// CallParts renders the requested stills and returns them as message parts.
//
//	(renderframes.callparts.1) Every entry of input.frames names an episode of
//	the bound unit and a finite atSec >= 0; an item id outside the unit, a
//	missing or non-numeric time, an empty list or more than
//	MaxFramesPerRender entries is refused with an error and no parts. (E1, S5)
//	(renderframes.callparts.2) The stills are rendered through the
//	FrameRenderer in one call, in request order; the result is one text part
//	naming the item id and time, then one image part per frame in the same
//	order, each carrying the JPEG bytes the renderer returned. (S5, R7)
//	(renderframes.callparts.3) The tool writes no file and returns no other
//	content: rendered stills are the skipper's only video evidence. (S5, R7)
//	(renderframes.callparts.4) Call returns the described text of the same
//	parts, so a text-only model still learns what was rendered. (S5)
func (t *seriesRenderFramesTool) CallParts(ctx context.Context, input models.Input) ([]models.Part, error) {
	requests, err := t.frameRequests(input)
	if err != nil {
		return nil, err
	}
	stills, err := t.render.Render(ctx, requests)
	if err != nil {
		return nil, err
	}
	return stillParts(t.unit, stills), nil
}

// Call returns the described text of the parts.
//
//	(renderframes.callparts.4)
func (t *seriesRenderFramesTool) Call(input models.Input) (string, error) {
	parts, err := t.CallParts(context.Background(), input)
	if err != nil {
		return "", err
	}
	return describeParts(parts), nil
}

// framesFieldName is the one input field the model fills: the list of frames
// to render. (renderframes.specification.1)
const framesFieldName = "frames"

// frameMIME is the MIME type of every rendered still: the renderer answers
// JPEG bytes. (renderframes.callparts.2)
const frameMIME = "image/jpeg"

// maxFramesPerRender is the README parameter MaxFramesPerRender: the most
// frames one call may ask for. (renderframes.callparts.1)
func maxFramesPerRender() int {
	return series.DefaultParams().MaxFramesPerRender
}

// frameRequests validates the request and turns it into the renderer's
// requests: one per entry, in request order, each bound to the request's own
// episode. Nothing renders until every entry has been checked, so a refused
// entry never leaves a rendered subset behind.
//
//	(renderframes.callparts.1)
func (t *seriesRenderFramesTool) frameRequests(input models.Input) ([]series.FrameRequest, error) {
	entries, err := framesInput(input)
	if err != nil {
		return nil, err
	}
	if len(entries) > maxFramesPerRender() {
		return nil, fmt.Errorf("series render frames: %d frames requested, over the limit of %d per render",
			len(entries), maxFramesPerRender())
	}
	requests := make([]series.FrameRequest, 0, len(entries))
	for index, entry := range entries {
		request, err := t.frameRequest(index, entry)
		if err != nil {
			return nil, err
		}
		requests = append(requests, request)
	}
	return requests, nil
}

// framesInput returns the entries of input.frames, refusing a missing or
// non-array field and an empty list. Each entry is decoded into the plain
// object the model sent, so the per-entry checks see the JSON the model
// produced.
//
//	(renderframes.callparts.1)
func framesInput(input models.Input) ([]map[string]any, error) {
	value, ok := input[framesFieldName]
	if !ok {
		return nil, fmt.Errorf("series render frames: %q is required: name at least one frame", framesFieldName)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("series render frames: %q: %w", framesFieldName, err)
	}
	var entries []map[string]any
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("series render frames: %q must be an array of {itemId, atSec} objects: %w",
			framesFieldName, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("series render frames: %q is empty: name at least one frame", framesFieldName)
	}
	return entries, nil
}

// frameRequest validates one entry and binds it to the episode of the bound
// unit it names: the path comes from the unit, never from the model.
//
//	(renderframes.callparts.1) (E1)
func (t *seriesRenderFramesTool) frameRequest(index int, entry map[string]any) (series.FrameRequest, error) {
	itemID, ok := stringField(entry, "itemId")
	if !ok || itemID == "" {
		return series.FrameRequest{}, fmt.Errorf(
			"series render frames: frames[%d]: itemId must be a non-empty string", index)
	}
	episode, ok := t.episode(itemID)
	if !ok {
		return series.FrameRequest{}, fmt.Errorf(
			"series render frames: frames[%d]: item id %q is not an episode of %q season %d",
			index, itemID, t.unit.ShowName, t.unit.Season)
	}
	atSec, err := atSecField(index, entry)
	if err != nil {
		return series.FrameRequest{}, err
	}
	return series.FrameRequest{ItemID: episode.ID, Path: episode.Path, AtSec: atSec}, nil
}

// episode returns the episode of the bound unit with id. (E1)
func (t *seriesRenderFramesTool) episode(id string) (series.Episode, bool) {
	for _, episode := range t.unit.Episodes {
		if episode.ID == id {
			return episode, true
		}
	}
	return series.Episode{}, false
}

// atSecField reads one entry's absolute media time: a finite number of
// seconds at or after zero.
//
//	(renderframes.callparts.1)
func atSecField(index int, entry map[string]any) (float64, error) {
	value, ok := entry["atSec"]
	if !ok {
		return 0, fmt.Errorf("series render frames: frames[%d]: atSec is required", index)
	}
	atSec, ok := value.(float64)
	if !ok {
		return 0, fmt.Errorf("series render frames: frames[%d]: atSec must be a number of seconds, got %v",
			index, value)
	}
	if math.IsNaN(atSec) || math.IsInf(atSec, 0) {
		return 0, fmt.Errorf("series render frames: frames[%d]: atSec must be finite, got %v", index, atSec)
	}
	if atSec < 0 {
		return 0, fmt.Errorf("series render frames: frames[%d]: atSec must be >= 0, got %v", index, atSec)
	}
	return atSec, nil
}

// stillParts turns the rendered stills into the tool result: one text part
// naming what was rendered, then one image part per still in the same order,
// each carrying the renderer's JPEG bytes. Nothing else is produced: no file
// is written and no other content is returned.
//
//	(renderframes.callparts.2) (renderframes.callparts.3)
func stillParts(unit series.ScanUnit, stills []series.Still) []models.Part {
	parts := make([]models.Part, 0, len(stills)+1)
	parts = append(parts, models.TextPart{Text: renderedText(unit, stills)})
	for _, still := range stills {
		parts = append(parts, models.ImagePart{
			MIME:   frameMIME,
			Origin: models.OriginTool,
			Data:   still.JPEG,
		})
	}
	return parts
}

// renderedText names every rendered still by episode item id and time, in
// request order. (renderframes.callparts.2)
func renderedText(unit series.ScanUnit, stills []series.Still) string {
	named := make([]string, 0, len(stills))
	for _, still := range stills {
		named = append(named, still.ItemID+" at "+formatAtSec(still.AtSec)+"s")
	}
	return fmt.Sprintf("rendered %d still(s) of %q season %d: %s",
		len(stills), unit.ShowName, unit.Season, strings.Join(named, ", "))
}

// formatAtSec renders a media time in whole milliseconds. (renderframes.callparts.2)
func formatAtSec(atSec float64) string {
	return strconv.FormatFloat(atSec, 'f', 3, 64)
}

// describeParts is the string form of the parts: every part's Describe joined
// by a newline, so a text-only model still learns what was rendered.
//
//	(renderframes.callparts.4)
func describeParts(parts []models.Part) string {
	described := make([]string, 0, len(parts))
	for _, part := range parts {
		described = append(described, part.Describe())
	}
	return strings.Join(described, "\n")
}
