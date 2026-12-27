package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/kinoview/internal/series"
)

// fakeFingerprinter serves one canned fingerprint per episode and one canned
// failure per episode, recording every episode it was asked for.
type fakeFingerprinter struct {
	fingerprints map[string]series.Fingerprint
	errs         map[string]error
	log          *[]string
}

func (f *fakeFingerprinter) Ensure(_ context.Context, ep series.Episode) (series.Fingerprint, error) {
	if f.log != nil {
		*f.log = append(*f.log, "ensure:"+ep.ID)
	}
	if err := f.errs[ep.ID]; err != nil {
		return series.Fingerprint{}, err
	}
	return f.fingerprints[ep.ID], nil
}

// fakeScanner returns canned candidates and records the fingerprints it was
// handed.
type fakeScanner struct {
	candidates []series.Candidate
	log        *[]string
	seen       []series.Fingerprint
	calls      int
}

func (s *fakeScanner) Scan(fingerprints []series.Fingerprint) []series.Candidate {
	if s.log != nil {
		*s.log = append(*s.log, "scan")
	}
	s.calls++
	s.seen = fingerprints
	return s.candidates
}

// repeatsUnit builds a scan unit of n episodes with their fingerprints and a
// fingerprinter serving them.
func repeatsUnit(n int) (series.ScanUnit, *fakeFingerprinter) {
	unit := series.ScanUnit{ShowKey: "test show", ShowName: "Test Show", Season: 1}
	fp := &fakeFingerprinter{
		fingerprints: map[string]series.Fingerprint{},
		errs:         map[string]error{},
	}
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("ep-%d", i)
		unit.Episodes = append(unit.Episodes, series.Episode{ID: id, Name: id, Season: 1, Episode: i})
		fp.fingerprints[id] = series.Fingerprint{
			ItemID:  id,
			Version: 1,
			Frames:  []series.Frame{{AtSec: float64(i), RMS: 0.5}},
		}
	}
	return unit, fp
}

// repeatsCandidates is the scanner output the returning tests compare against.
func repeatsCandidates() []series.Candidate {
	return []series.Candidate{
		{
			Support: 3,
			Score:   0.97,
			Segments: []series.CandidateSegment{
				{ItemID: "ep-1", StartSec: 12, EndSec: 74},
				{ItemID: "ep-2", StartSec: 14, EndSec: 76},
				{ItemID: "ep-3", StartSec: 11, EndSec: 73},
			},
		},
		{
			Support: 2,
			Score:   0.91,
			Segments: []series.CandidateSegment{
				{ItemID: "ep-1", StartSec: 400, EndSec: 430},
				{ItemID: "ep-3", StartSec: 398, EndSec: 428},
			},
		},
	}
}

// repeatsBodyOf parses one tool body into its candidates.
func repeatsBodyOf(t *testing.T, body string) []series.Candidate {
	t.Helper()
	var got repeatsBody
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatalf("body is not valid JSON: %v: %q", err, body)
	}
	return got.Candidates
}

func TestSeriesFindRepeatsTool_ReturnsCandidates(t *testing.T) {
	t.Run("findrepeats.call.1 three episodes are ensured then scanned and the candidates returned verbatim", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		log := []string{}
		fp.log = &log
		want := repeatsCandidates()
		sc := &fakeScanner{candidates: want, log: &log}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}

		wantLog := []string{"ensure:ep-1", "ensure:ep-2", "ensure:ep-3", "scan"}
		if !reflect.DeepEqual(log, wantLog) {
			t.Fatalf("call order: got %v, want %v", log, wantLog)
		}
		if sc.calls != 1 {
			t.Fatalf("scan calls: got %d, want 1", sc.calls)
		}
		wantSeen := []series.Fingerprint{
			fp.fingerprints["ep-1"], fp.fingerprints["ep-2"], fp.fingerprints["ep-3"],
		}
		if !reflect.DeepEqual(sc.seen, wantSeen) {
			t.Fatalf("scanned fingerprints: got %+v, want %+v", sc.seen, wantSeen)
		}
		if got := repeatsBodyOf(t, body); !reflect.DeepEqual(got, want) {
			t.Fatalf("candidates: got %+v, want %+v", got, want)
		}
	})

	t.Run("findrepeats.call.1 an empty scan returns an empty candidate list", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		sc := &fakeScanner{}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if body != `{"candidates":[]}` {
			t.Fatalf("body: got %q, want %q", body, `{"candidates":[]}`)
		}
	})

	t.Run("findrepeats.call.1 each candidate carries support score and segment item id, start and end", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		sc := &fakeScanner{candidates: repeatsCandidates()}
		tool, _ := NewSeriesFindRepeatsTool(unit, fp, sc)

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		var raw struct {
			Candidates []map[string]any `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(body), &raw); err != nil {
			t.Fatalf("body is not valid JSON: %v", err)
		}
		if len(raw.Candidates) != 2 {
			t.Fatalf("candidates: got %d, want 2", len(raw.Candidates))
		}
		for _, candidate := range raw.Candidates {
			for _, key := range []string{"support", "score", "segments"} {
				if _, ok := candidate[key]; !ok {
					t.Errorf("candidate %v is missing %q", candidate, key)
				}
			}
			segments, ok := candidate["segments"].([]any)
			if !ok || len(segments) == 0 {
				t.Fatalf("candidate segments: got %v", candidate["segments"])
			}
			segment, ok := segments[0].(map[string]any)
			if !ok {
				t.Fatalf("segment is not an object: %v", segments[0])
			}
			for _, key := range []string{"itemId", "startSec", "endSec"} {
				if _, ok := segment[key]; !ok {
					t.Errorf("segment %v is missing %q", segment, key)
				}
			}
		}
	})
}

func TestSeriesFindRepeatsTool_FewFingerprints(t *testing.T) {
	t.Run("findrepeats.call.2 one of three fingerprinted is an error naming the counts", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		fp.errs["ep-2"] = errors.New("decode failed")
		fp.errs["ep-3"] = errors.New("decode failed")
		sc := &fakeScanner{}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err == nil {
			t.Fatal("expected an error when fewer than two episodes fingerprint")
		}
		if !strings.Contains(err.Error(), "1 of 3") {
			t.Fatalf("error: got %q, want it to name 1 of 3", err.Error())
		}
		if body != "" {
			t.Fatalf("body: got %q, want no body", body)
		}
		if sc.calls != 0 {
			t.Fatalf("scan calls: got %d, want 0", sc.calls)
		}
	})

	t.Run("findrepeats.call.2 no fingerprints at all is an error naming the counts", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		for _, ep := range unit.Episodes {
			fp.errs[ep.ID] = errors.New("decode failed")
		}
		sc := &fakeScanner{}
		tool, _ := NewSeriesFindRepeatsTool(unit, fp, sc)

		body, err := tool.Call(models.Input{})
		if err == nil {
			t.Fatal("expected an error when no episode fingerprints")
		}
		if !strings.Contains(err.Error(), "0 of 3") {
			t.Fatalf("error: got %q, want it to name 0 of 3", err.Error())
		}
		if body != "" {
			t.Fatalf("body: got %q, want no body", body)
		}
	})
}

func TestSeriesFindRepeatsTool_SkipsFailedEpisode(t *testing.T) {
	t.Run("findrepeats.call.3 the two successful fingerprints still scan", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		fp.errs["ep-2"] = errors.New("decode failed")
		want := repeatsCandidates()
		sc := &fakeScanner{candidates: want}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		wantSeen := []series.Fingerprint{fp.fingerprints["ep-1"], fp.fingerprints["ep-3"]}
		if !reflect.DeepEqual(sc.seen, wantSeen) {
			t.Fatalf("scanned fingerprints: got %+v, want %+v", sc.seen, wantSeen)
		}
		if got := repeatsBodyOf(t, body); !reflect.DeepEqual(got, want) {
			t.Fatalf("candidates: got %+v, want %+v", got, want)
		}
	})
}

func TestSeriesFindRepeatsTool_IgnoresInputs(t *testing.T) {
	t.Run("findrepeats.call.4 an item id outside the unit never reaches the scan", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		sc := &fakeScanner{candidates: repeatsCandidates()}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		empty, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		first := append([]series.Fingerprint(nil), sc.seen...)

		withInput, err := tool.Call(models.Input{"itemId": "not-in-unit"})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if withInput != empty {
			t.Fatalf("body with input: got %q, want %q", withInput, empty)
		}
		if !reflect.DeepEqual(sc.seen, first) {
			t.Fatalf("scanned fingerprints with input: got %+v, want %+v", sc.seen, first)
		}
		for _, fingerprint := range sc.seen {
			if fingerprint.ItemID == "not-in-unit" {
				t.Fatalf("input item id reached the scan: %+v", sc.seen)
			}
		}
		if len(sc.seen) != len(unit.Episodes) {
			t.Fatalf("scanned fingerprints: got %d, want the %d bound episodes", len(sc.seen), len(unit.Episodes))
		}
	})
}

func TestSeriesFindRepeatsTool_NoKind(t *testing.T) {
	t.Run("findrepeats.call.5 the body carries no kind key anywhere", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		sc := &fakeScanner{candidates: repeatsCandidates()}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		body, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
		if strings.Contains(body, "kind") {
			t.Fatalf("body carries a kind: %q", body)
		}
		var decoded any
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			t.Fatalf("body is not valid JSON: %v", err)
		}
		if key := findKey(decoded, "kind"); key {
			t.Fatalf("body carries a kind key: %q", body)
		}
	})
}

// findKey reports whether any object in v carries key.
func findKey(v any, key string) bool {
	switch value := v.(type) {
	case map[string]any:
		if _, ok := value[key]; ok {
			return true
		}
		for _, child := range value {
			if findKey(child, key) {
				return true
			}
		}
	case []any:
		for _, child := range value {
			if findKey(child, key) {
				return true
			}
		}
	}
	return false
}

func TestSeriesFindRepeatsTool_Deterministic(t *testing.T) {
	t.Run("findrepeats.call.6 two calls over the same fingerprints return byte-identical bodies", func(t *testing.T) {
		unit, fp := repeatsUnit(3)
		sc := &fakeScanner{candidates: repeatsCandidates()}
		tool, err := NewSeriesFindRepeatsTool(unit, fp, sc)
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		first, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected first call error: %v", err)
		}
		second, err := tool.Call(models.Input{})
		if err != nil {
			t.Fatalf("unexpected second call error: %v", err)
		}
		if first != second {
			t.Fatalf("bodies differ:\nfirst:  %q\nsecond: %q", first, second)
		}
	})
}

func TestSeriesFindRepeatsTool_Specification(t *testing.T) {
	t.Run("findrepeats.specification.1 the schema takes no properties and none are required", func(t *testing.T) {
		unit, fp := repeatsUnit(2)
		tool, err := NewSeriesFindRepeatsTool(unit, fp, &fakeScanner{})
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}

		spec := tool.Specification()
		if spec.Name != "series_find_repeats" {
			t.Fatalf("name: got %q, want %q", spec.Name, "series_find_repeats")
		}
		if spec.Inputs == nil {
			t.Fatal("inputs: got nil, want an input schema")
		}
		if spec.Inputs.Type != "object" {
			t.Fatalf("input type: got %q, want %q", spec.Inputs.Type, "object")
		}
		if len(spec.Inputs.Properties) != 0 {
			t.Fatalf("properties: got %v, want none", spec.Inputs.Properties)
		}
		if len(spec.Inputs.Required) != 0 {
			t.Fatalf("required: got %v, want none", spec.Inputs.Required)
		}
	})
}

func TestNewSeriesFindRepeatsTool_NilDeps(t *testing.T) {
	unit, fp := repeatsUnit(2)

	t.Run("newfindrepeats.1 a nil fingerprinter is an error", func(t *testing.T) {
		tool, err := NewSeriesFindRepeatsTool(unit, nil, &fakeScanner{})
		if err == nil {
			t.Fatal("expected a constructor error for a nil fingerprinter")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newfindrepeats.1 a nil scanner is an error", func(t *testing.T) {
		tool, err := NewSeriesFindRepeatsTool(unit, fp, nil)
		if err == nil {
			t.Fatal("expected a constructor error for a nil scanner")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newfindrepeats.1 a unit with no episodes is an error", func(t *testing.T) {
		tool, err := NewSeriesFindRepeatsTool(series.ScanUnit{ShowKey: "test show", Season: 1}, fp, &fakeScanner{})
		if err == nil {
			t.Fatal("expected a constructor error for a unit with no episodes")
		}
		if tool != nil {
			t.Fatalf("tool: got %v, want nil", tool)
		}
	})

	t.Run("newfindrepeats.1 a complete set of dependencies constructs the tool", func(t *testing.T) {
		tool, err := NewSeriesFindRepeatsTool(unit, fp, &fakeScanner{})
		if err != nil {
			t.Fatalf("unexpected constructor error: %v", err)
		}
		if tool == nil {
			t.Fatal("tool: got nil, want the bound tool")
		}
		if _, err := tool.Call(models.Input{}); err != nil {
			t.Fatalf("unexpected call error: %v", err)
		}
	})
}
