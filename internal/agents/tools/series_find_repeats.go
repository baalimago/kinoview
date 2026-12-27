package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

type seriesFindRepeatsTool struct {
	unit series.ScanUnit
	fp   series.Fingerprinter
	sc   series.Scanner
}

// NewSeriesFindRepeatsTool returns the tool bound to one scan unit.
//
//	(newfindrepeats.1) A unit with no episodes, a nil fingerprinter or a nil
//	scanner is an error. (E1)
func NewSeriesFindRepeatsTool(unit series.ScanUnit, fp series.Fingerprinter, sc series.Scanner) (*seriesFindRepeatsTool, error) {
	if len(unit.Episodes) == 0 {
		return nil, fmt.Errorf("series find repeats: scan unit %q has no episodes", unit.ShowKey)
	}
	if fp == nil {
		return nil, fmt.Errorf("series find repeats: fingerprinter must not be nil")
	}
	if sc == nil {
		return nil, fmt.Errorf("series find repeats: scanner must not be nil")
	}
	return &seriesFindRepeatsTool{unit: unit, fp: fp, sc: sc}, nil
}

// Specification describes the tool to the model.
//
//	(findrepeats.specification.1) The name is exactly "series_find_repeats" and
//	the input schema takes no properties: the scan is always the bound unit's.
//	(E1)
func (t *seriesFindRepeatsTool) Specification() models.Specification {
	return models.Specification{
		Name:        "series_find_repeats",
		Description: "Fingerprint every episode of the bound season and return its repeated interval candidates. Takes no arguments: the scan is always the bound scan unit's.",
		Inputs: &models.InputSchema{
			Type:       "object",
			Required:   []string{},
			Properties: map[string]models.ParameterObject{},
		},
	}
}

// Call runs the scan of the bound unit.
//
//	(findrepeats.call.1) The fingerprinter is asked for every episode of the
//	unit and the scanner is run over the fingerprints that succeeded; the tool
//	returns {"candidates":[…]} holding the scanner's candidates unchanged —
//	support, score and each episode's itemId, startSec and endSec, in the
//	scanner's order. (E6, S3, S4)
//	(findrepeats.call.2) Fewer than two episodes fingerprinted is an error
//	naming how many of how many succeeded, and no candidates. (E6)
//	(findrepeats.call.3) An episode whose fingerprint failed is left out of the
//	scan; two remaining episodes still scan. (E6)
//	(findrepeats.call.4) Any input field is ignored, so an item id outside the
//	unit cannot reach the scan. (E1)
//	(findrepeats.call.5) The tool returns candidates only: it assigns no kind,
//	and it writes no skippable segment. (R6)
//	(findrepeats.call.6) The tool makes no model or network call and returns the
//	same body for the same fingerprints. (R2)
func (t *seriesFindRepeatsTool) Call(input models.Input) (string, error) {
	_ = input // ignored: the scan is always the bound unit's. (findrepeats.call.4)
	fingerprints := t.fingerprints(context.Background())
	if len(fingerprints) < minRepeatEpisodes {
		return "", fmt.Errorf(
			"series find repeats: %d of %d episodes fingerprinted, need at least %d",
			len(fingerprints), len(t.unit.Episodes), minRepeatEpisodes,
		)
	}
	return encodeCandidates(t.sc.Scan(fingerprints))
}

// minRepeatEpisodes is the fewest fingerprinted episodes a scan needs: a
// repeat is shared by at least two episodes. (E6)
const minRepeatEpisodes = 2

// repeatsBody is the tool's JSON body: the scanner's candidates under one key.
type repeatsBody struct {
	Candidates []series.Candidate `json:"candidates"`
}

// fingerprints ensures the fingerprint of every episode of the bound unit and
// returns the ones that succeeded, in unit order. A failed episode is left out
// of the scan.
//
//	(findrepeats.call.1) (findrepeats.call.3)
func (t *seriesFindRepeatsTool) fingerprints(ctx context.Context) []series.Fingerprint {
	succeeded := make([]series.Fingerprint, 0, len(t.unit.Episodes))
	for _, episode := range t.unit.Episodes {
		fingerprint, err := t.fp.Ensure(ctx, episode)
		if err != nil {
			continue
		}
		succeeded = append(succeeded, fingerprint)
	}
	return succeeded
}

// encodeCandidates renders the scanner's candidates as the tool body, holding
// them unchanged and in the scanner's order; an empty scan still yields an
// empty list, never null.
//
//	(findrepeats.call.1) (findrepeats.call.5) (findrepeats.call.6)
func encodeCandidates(candidates []series.Candidate) (string, error) {
	if candidates == nil {
		candidates = []series.Candidate{}
	}
	body, err := json.Marshal(repeatsBody{Candidates: candidates})
	if err != nil {
		return "", fmt.Errorf("series find repeats: encode candidates: %w", err)
	}
	return string(body), nil
}
