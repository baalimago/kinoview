package series

import (
	"encoding/json"
	"math"
	"slices"
	"testing"
)

// scannerImpl is one implementation of the scanner contract. Every contract
// test runs against each implementation, including fakes.
type scannerImpl struct {
	name string
	new  func(Params) Scanner
}

func scannerImplementations() []scannerImpl {
	return []scannerImpl{
		{name: "NewScanner", new: NewScanner},
	}
}

// scanHop is the frame spacing of the default parameters.
const scanHop = 0.25

func mustScanner(t *testing.T, impl scannerImpl, p Params) Scanner {
	t.Helper()
	s := impl.new(p)
	if s == nil {
		t.Fatal("NewScanner returned nil")
	}
	return s
}

// signVector returns the unit 16-band vector of a bit pattern: component i is
// +0.25 when bit i is set and -0.25 otherwise. No component sits inside the
// default probe margin, so a signVector frame probes no one-bit flip.
func signVector(pattern int) []float32 {
	vector := make([]float32, 16)
	for i := range vector {
		if pattern&(1<<i) != 0 {
			vector[i] = 0.25
			continue
		}
		vector[i] = -0.25
	}
	return vector
}

// rotatedVector returns a unit vector at cosine c from vector: c*u plus
// sqrt(1-c²) times an orthogonal vector, so every component keeps its sign
// and its anchor key.
func rotatedVector(vector []float32, c float64) []float32 {
	w := make([]float32, len(vector))
	for i := range vector {
		if i < len(vector)/2 {
			w[i] = vector[i]
			continue
		}
		w[i] = -vector[i]
	}
	scale := math.Sqrt(1 - c*c)
	out := make([]float32, len(vector))
	for i := range vector {
		out[i] = float32(c*float64(vector[i]) + scale*float64(w[i]))
	}
	return out
}

// runVectors returns n distinct 16-band vectors whose patterns start at first.
func runVectors(first, n int) [][]float32 {
	out := make([][]float32, n)
	for i := range out {
		out[i] = signVector(first + i)
	}
	return out
}

func frameAt(index int, vector []float32) Frame {
	return Frame{AtSec: float64(index) * scanHop, RMS: 0.1, Vector: vector}
}

func silentFrameAt(index int) Frame {
	return Frame{AtSec: float64(index) * scanHop, Silent: true}
}

// episodeOf returns a fingerprint of total frames, every frame silent until a
// run is placed on it.
func episodeOf(itemID string, total int) Fingerprint {
	frames := make([]Frame, total)
	for i := range frames {
		frames[i] = silentFrameAt(i)
	}
	return Fingerprint{
		ItemID:  itemID,
		Size:    1024,
		Version: 1,
		Window:  DefaultParams().Window,
		Frames:  frames,
	}
}

// placeRun writes content into the frames starting at start.
func placeRun(ep *Fingerprint, start int, content [][]float32) {
	for i, vector := range content {
		ep.Frames[start+i] = frameAt(start+i, vector)
	}
}

func segmentsOfItem(c Candidate, itemID string) []CandidateSegment {
	var out []CandidateSegment
	for _, segment := range c.Segments {
		if segment.ItemID == itemID {
			out = append(out, segment)
		}
	}
	return out
}

func candidateJSON(t *testing.T, candidates []Candidate) string {
	t.Helper()
	raw, err := json.Marshal(candidates)
	if err != nil {
		t.Fatalf("marshal candidates: %v", err)
	}
	return string(raw)
}

func TestScannerContract_Support(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.1 scanner.scan.3 four episodes sharing one 12 s run yield one candidate of support 4", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 48)
				starts := map[string]int{"ep-a": 0, "ep-b": 120, "ep-c": 40, "ep-d": 200}
				fingerprints := make([]Fingerprint, 0, len(starts))
				for _, id := range []string{"ep-a", "ep-b", "ep-c", "ep-d"} {
					ep := episodeOf(id, 280)
					placeRun(&ep, starts[id], content)
					fingerprints = append(fingerprints, ep)
				}

				got := mustScanner(t, impl, p).Scan(fingerprints)
				if len(got) != 1 {
					t.Fatalf("expected the six pairwise matches to cluster into one candidate, got %d: %+v", len(got), got)
				}
				candidate := got[0]
				if candidate.Support != 4 {
					t.Fatalf("Support = %d, want 4", candidate.Support)
				}
				if len(candidate.Segments) != 4 {
					t.Fatalf("expected one merged segment per episode, got %d: %+v", len(candidate.Segments), candidate.Segments)
				}
				for i, wantID := range []string{"ep-a", "ep-b", "ep-c", "ep-d"} {
					segment := candidate.Segments[i]
					if segment.ItemID != wantID {
						t.Fatalf("segment %d: ItemID = %q, want %q (segments ordered by ItemID)", i, segment.ItemID, wantID)
					}
					wantStart := float64(starts[wantID]) * p.HopSec
					wantEnd := wantStart + float64(len(content)-1)*p.HopSec + p.FrameWindowSec
					if math.Abs(segment.StartSec-wantStart) > 1e-9 || math.Abs(segment.EndSec-wantEnd) > 1e-9 {
						t.Fatalf("segment %d (%s) = [%v, %v), want [%v, %v)", i, wantID, segment.StartSec, segment.EndSec, wantStart, wantEnd)
					}
				}
				if candidate.Score < 0.90 {
					t.Fatalf("Score = %v, want at least the 0.90 match threshold", candidate.Score)
				}
			})
		})
	}
}

func TestScannerContract_MinDuration(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.2 a 10 frame run yields nothing, a 12 frame run a match, and gap frames do not count towards the duration", func(t *testing.T) {
				p := DefaultParams()
				a := episodeOf("ep-a", 120)
				b := episodeOf("ep-b", 120)
				placeRun(&a, 0, runVectors(1, 10))    // 2.5 s
				placeRun(&b, 10, runVectors(1, 10))   // same offset 10
				placeRun(&a, 30, runVectors(101, 12)) // 3.0 s
				placeRun(&b, 40, runVectors(101, 12))
				// 11 matched frames over a 12 frame span: a gap frame never counts.
				placeRun(&a, 60, runVectors(201, 6))
				placeRun(&a, 67, runVectors(207, 5))
				placeRun(&b, 70, runVectors(201, 6))
				placeRun(&b, 77, runVectors(207, 5))

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != 1 {
					t.Fatalf("expected only the 12 frame run to yield a candidate, got %d: %+v", len(got), got)
				}
				segments := segmentsOfItem(got[0], "ep-a")
				if len(segments) != 1 {
					t.Fatalf("expected one ep-a segment, got %+v", segments)
				}
				if math.Abs(segments[0].StartSec-7.5) > 1e-9 {
					t.Fatalf("StartSec = %v, want 7.5 (frame 30 of the 12 frame run)", segments[0].StartSec)
				}
				if math.Abs(segments[0].EndSec-(41*scanHop+p.FrameWindowSec)) > 1e-9 {
					t.Fatalf("EndSec = %v, want %v", segments[0].EndSec, 41*scanHop+p.FrameWindowSec)
				}
			})
		})
	}
}

func TestScannerContract_GapFrames(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.2 one gap frame neither splits a run nor extends it nor enters the score", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 14)
				a := episodeOf("ep-a", 14)
				b := episodeOf("ep-b", 34)
				placeRun(&a, 0, content)
				placeRun(&b, 20, content)
				// frame 7 of the run mismatches on both sides
				a.Frames[7] = frameAt(7, signVector(500))
				b.Frames[27] = frameAt(27, signVector(600))

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != 1 {
					t.Fatalf("expected the single gap frame to leave one candidate, got %d: %+v", len(got), got)
				}
				segment := got[0].Segments[0]
				if segment.StartSec != a.Frames[0].AtSec {
					t.Fatalf("StartSec = %v, want the first matched frame at %v", segment.StartSec, a.Frames[0].AtSec)
				}
				wantEnd := a.Frames[13].AtSec + p.FrameWindowSec
				if math.Abs(segment.EndSec-wantEnd) > 1e-9 {
					t.Fatalf("EndSec = %v, want %v (the last matched frame plus one window, never the gap)", segment.EndSec, wantEnd)
				}
				if math.Abs(got[0].Score-1) > 1e-6 {
					t.Fatalf("Score = %v, want the mean of the 13 matched cosines, 1.0", got[0].Score)
				}
			})
		})
	}
}

func TestScannerContract_VoteCaps(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.1 a key over MaxKeyOccurrences votes nothing and one at the cap still votes", func(t *testing.T) {
				p := DefaultParams()
				over := repeatedFrames(17)
				if got := mustScanner(t, impl, p).Scan(over); len(got) != 0 {
					t.Fatalf("17 copies of one key exceed the cap of %d and must cast no votes, got %+v", p.MaxKeyOccurrences, got)
				}
				atCap := repeatedFrames(p.MaxKeyOccurrences)
				if got := mustScanner(t, impl, p).Scan(atCap); len(got) != 1 {
					t.Fatalf("expected a candidate at the cap of %d occurrences, got %d", p.MaxKeyOccurrences, len(got))
				}
			})

			t.Run("scanner.scan.1 a component inside ProbeMargin probes a one-bit flip", func(t *testing.T) {
				p := DefaultParams()
				near := []float32{-0.01, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25}
				far := append([]float32{0.01}, near[1:]...)
				if cosine(near, far) < p.MinCosine {
					t.Fatalf("test fixture: cosine %v is below %v", cosine(near, far), p.MinCosine)
				}
				got := mustScanner(t, impl, p).Scan(probePair(near, far))
				if len(got) != 1 {
					t.Fatalf("expected the 0.01 component to probe the flipped key and find the repeat, got %+v", got)
				}
			})

			t.Run("scanner.scan.1 a component outside ProbeMargin probes no flip", func(t *testing.T) {
				p := DefaultParams()
				outside := []float32{-0.09, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25, 0.25}
				mirror := append([]float32{0.09}, outside[1:]...)
				if cosine(outside, mirror) < p.MinCosine {
					t.Fatalf("test fixture: cosine %v is below %v, so only the vote margin can reject it", cosine(outside, mirror), p.MinCosine)
				}
				got := mustScanner(t, impl, p).Scan(probePair(outside, mirror))
				if len(got) != 0 {
					t.Fatalf("expected no vote from a component at 0.09, outside the %v margin, got %+v", p.ProbeMargin, got)
				}
			})
		})
	}
}

// repeatedFrames returns one pair of episodes whose 12 frame runs share a
// single anchor key held by copies frames of the second episode.
func repeatedFrames(copies int) []Fingerprint {
	content := [][]float32{signVector(1)}
	run := make([][]float32, 12)
	for i := range run {
		run[i] = content[0]
	}
	a := episodeOf("ep-a", 130)
	b := episodeOf("ep-b", 130)
	placeRun(&a, 0, run)
	placeRun(&b, 30, run)
	for i := 12; i < copies; i++ {
		b.Frames[100+i-12] = frameAt(100+i-12, content[0])
	}
	return []Fingerprint{a, b}
}

// probePair returns one pair of episodes sharing a 12 frame run of far in ep-b
// and near in ep-a.
func probePair(near, far []float32) []Fingerprint {
	a := episodeOf("ep-a", 60)
	b := episodeOf("ep-b", 60)
	for i := range 12 {
		a.Frames[i] = frameAt(i, near)
		b.Frames[30+i] = frameAt(30+i, far)
	}
	return []Fingerprint{a, b}
}

func TestScannerContract_PeakCap(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.1 at most MaxPeaks offsets of one pair are verified", func(t *testing.T) {
				p := DefaultParams()
				a := episodeOf("ep-a", 170)
				b := episodeOf("ep-b", 290)
				for k := range 10 {
					content := runVectors(1000+12*k, 12)
					placeRun(&a, 16*k, content)
					placeRun(&b, 30+26*k, content)
				}

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != p.MaxPeaks {
					t.Fatalf("expected exactly %d of the 10 nominated offsets verified, got %d: %+v", p.MaxPeaks, len(got), got)
				}
				starts := make([]float64, 0, len(got))
				for _, candidate := range got {
					starts = append(starts, candidate.Segments[0].StartSec)
				}
				slices.Sort(starts)
				for k := 0; k < p.MaxPeaks; k++ {
					if math.Abs(starts[k]-float64(4*k)) > 1e-9 {
						t.Fatalf("run %d: StartSec = %v, want %v; verifies offsets out of vote order: %v", k, starts[k], float64(4*k), starts)
					}
				}
			})
		})
	}
}

func TestScannerContract_SameEpisodeLink(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.3 same-episode intervals overlapping by 60 percent merge into one segment", func(t *testing.T) {
				a, b, c := overlapScenario(16)
				got := mustScanner(t, impl, DefaultParams()).Scan([]Fingerprint{a, b, c})
				if len(got) != 1 {
					t.Fatalf("expected one candidate, got %d: %+v", len(got), got)
				}
				if got[0].Support != 3 {
					t.Fatalf("Support = %d, want 3", got[0].Support)
				}
				segments := segmentsOfItem(got[0], "ep-a")
				if len(segments) != 1 {
					t.Fatalf("expected the 60 percent overlapping ep-a intervals to merge into one segment, got %+v", segments)
				}
				if math.Abs(segments[0].EndSec-14.25) > 1e-9 {
					t.Fatalf("merged ep-a segment = [%v, %v), want an end of 14.25", segments[0].StartSec, segments[0].EndSec)
				}
			})

			t.Run("scanner.scan.3 same-episode intervals overlapping by 40 percent stay two segments", func(t *testing.T) {
				a, b, c := overlapScenario(24)
				got := mustScanner(t, impl, DefaultParams()).Scan([]Fingerprint{a, b, c})
				if len(got) != 1 {
					t.Fatalf("expected one candidate, got %d: %+v", len(got), got)
				}
				if got[0].Support != 3 {
					t.Fatalf("Support = %d, want 3", got[0].Support)
				}
				segments := segmentsOfItem(got[0], "ep-a")
				if len(segments) != 2 {
					t.Fatalf("expected the 40 percent overlapping ep-a intervals to stay two segments, got %+v", segments)
				}
				if math.Abs(segments[0].StartSec) > 1e-9 || math.Abs(segments[1].StartSec-6) > 1e-9 {
					t.Fatalf("expected ep-a segments at 0 and 6, got %+v", segments)
				}
			})
		})
	}
}

// overlapScenario builds three episodes whose shared runs make ep-a hold two
// intervals shift seconds apart: a 10 s run of X at 0 and of Y at shift, where
// Y carries the overlap of X. A shift of 4 s overlaps by 60 percent, 6 s by 40.
// ep-b holds X and ep-c holds Y, so ep-a's two intervals arrive through two
// different matches.
func overlapScenario(shift int) (Fingerprint, Fingerprint, Fingerprint) {
	const runLen = 40
	x := runVectors(1, runLen)
	y := make([][]float32, runLen)
	overlap := runLen - shift
	copy(y, x[shift:])
	for i := overlap; i < runLen; i++ {
		y[i] = signVector(3000 + i)
	}
	a := episodeOf("ep-a", runLen+shift)
	for i := range runLen {
		a.Frames[i] = frameAt(i, x[i])
	}
	for i := range runLen {
		a.Frames[shift+i] = frameAt(shift+i, y[i])
	}
	b := episodeOf("ep-b", runLen)
	placeRun(&b, 0, x)
	c := episodeOf("ep-c", runLen)
	placeRun(&c, 0, y)
	return a, b, c
}

func TestScannerContract_OrderAndCap(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.4 twenty of twenty five candidates return ordered by support then score then ItemID then StartSec", func(t *testing.T) {
				p := DefaultParams()
				fingerprints := orderCapEpisodes()
				got := mustScanner(t, impl, p).Scan(fingerprints)
				if len(got) != p.MaxCandidates {
					t.Fatalf("expected the %d candidate cap to trim 25 candidates, got %d", p.MaxCandidates, len(got))
				}
				wantSupport := []int{4, 4, 4, 4, 4, 4, 3, 3, 3, 3, 3, 3, 3, 3, 2, 2, 2, 2, 2, 2}
				for i, candidate := range got {
					if candidate.Support != wantSupport[i] {
						t.Fatalf("candidate %d: Support = %d, want %d (order: %+v)", i, candidate.Support, wantSupport[i], got)
					}
				}
				for i := 1; i < len(got); i++ {
					previous, current := got[i-1], got[i]
					if previous.Support == current.Support && previous.Score < current.Score-1e-9 {
						t.Fatalf("candidate %d scores %v above candidate %d at %v within support %d", i-1, previous.Score, i, current.Score, current.Support)
					}
				}
				// support 3: the three perfect runs (slots 11..13) outrank the five 0.95 ones (slots 6..10)
				wantStarts := []float64{0, 4, 8, 12, 16, 20, 44, 48, 52, 24, 28, 32, 36, 40, 56, 60, 64, 68, 72, 76}
				for i, candidate := range got {
					first := candidate.Segments[0]
					if math.Abs(first.StartSec-wantStarts[i]) > 1e-9 {
						t.Fatalf("candidate %d: first segment = %s at %v, want start %v (order: %+v)", i, first.ItemID, first.StartSec, wantStarts[i], got)
					}
				}
				wantFirstItem := []string{
					"ep-a", "ep-a", "ep-a", "ep-a", "ep-a", "ep-a",
					"ep-a", "ep-a", "ep-a", "ep-a", "ep-a", "ep-a", "ep-a", "ep-a",
					"ep-a", "ep-a", "ep-a", "ep-a", "ep-a", "ep-c",
				}
				for i, candidate := range got {
					if candidate.Segments[0].ItemID != wantFirstItem[i] {
						t.Fatalf("candidate %d: first segment ItemID = %s, want %s", i, candidate.Segments[0].ItemID, wantFirstItem[i])
					}
				}
			})
		})
	}
}

// orderCapEpisodes builds 4 episodes holding 25 repeated contents: 6 shared by
// all four, 8 by three (3 perfect, 5 at cosine 0.95) and 11 by two.
func orderCapEpisodes() []Fingerprint {
	const slots = 25
	const slotFrames = 16
	ids := []string{"ep-a", "ep-b", "ep-c", "ep-d"}
	fingerprints := make([]Fingerprint, 0, len(ids))
	for _, id := range ids {
		fingerprints = append(fingerprints, episodeOf(id, slots*slotFrames+4))
	}
	place := func(slot int, members map[string]bool, cosine float64) {
		content := runVectors(10000+12*slot, 12)
		anchor := ""
		for _, id := range ids {
			if members[id] {
				anchor = id
				break
			}
		}
		for index, id := range ids {
			if !members[id] {
				continue
			}
			scale := 1.0
			if id != anchor {
				scale = cosine
			}
			for i, vector := range content {
				frame := vector
				if scale != 1 {
					frame = rotatedVector(vector, scale)
				}
				fingerprints[index].Frames[slotFrames*slot+i] = frameAt(slotFrames*slot+i, frame)
			}
		}
	}
	all := map[string]bool{"ep-a": true, "ep-b": true, "ep-c": true, "ep-d": true}
	three := map[string]bool{"ep-a": true, "ep-b": true, "ep-c": true}
	ab := map[string]bool{"ep-a": true, "ep-b": true}
	cd := map[string]bool{"ep-c": true, "ep-d": true}
	bd := map[string]bool{"ep-b": true, "ep-d": true}
	for slot := range 6 {
		place(slot, all, 1)
	}
	for slot := 6; slot < 11; slot++ {
		place(slot, three, 0.95)
	}
	for slot := 11; slot < 14; slot++ {
		place(slot, three, 1)
	}
	for slot := 14; slot < 19; slot++ {
		place(slot, ab, 1)
	}
	for slot := 19; slot < 22; slot++ {
		place(slot, cd, 1)
	}
	for slot := 22; slot < 25; slot++ {
		place(slot, bd, 0.95)
	}
	return fingerprints
}

func TestScannerContract_OrderIndependent(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.5 the same fingerprints in any input order return byte identical candidates", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 20)
				base := make([]Fingerprint, 0, 4)
				for i, id := range []string{"ep-a", "ep-b", "ep-c", "ep-d"} {
					ep := episodeOf(id, 120)
					placeRun(&ep, 10+20*i, content)
					base = append(base, ep)
				}
				want := candidateJSON(t, mustScanner(t, impl, p).Scan(base))
				orders := [][]Fingerprint{
					{base[3], base[2], base[1], base[0]},
					{base[1], base[3], base[0], base[2]},
					{base[2], base[0], base[3], base[1]},
				}
				for i, order := range orders {
					if got := candidateJSON(t, mustScanner(t, impl, p).Scan(order)); got != want {
						t.Fatalf("permutation %d returned different candidates:\ngot  %s\nwant %s", i, got, want)
					}
				}
			})
		})
	}
}

func TestScannerContract_Deterministic(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("newscanner.1 scanner.scan.5 one input scanned twice through fresh instances returns equal results", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 16)
				a := episodeOf("ep-a", 80)
				b := episodeOf("ep-b", 80)
				placeRun(&a, 4, content)
				placeRun(&b, 40, content)
				fingerprints := []Fingerprint{a, b}

				first := candidateJSON(t, mustScanner(t, impl, p).Scan(fingerprints))
				second := candidateJSON(t, mustScanner(t, impl, p).Scan(fingerprints))
				if first != second {
					t.Fatalf("two fresh scanners over one input differ:\nfirst  %s\nsecond %s", first, second)
				}
				if first == "null" || first == "[]" {
					t.Fatalf("expected the shared run to yield a candidate, got %s", first)
				}
			})
		})
	}
}

func TestScannerContract_ShortRepeat(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.6 a 15 frame repeat of support 2 is returned with no kind", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 15)
				a := episodeOf("ep-a", 20)
				b := episodeOf("ep-b", 40)
				placeRun(&a, 0, content)
				placeRun(&b, 20, content)

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != 1 {
					t.Fatalf("expected the 15 frame repeat to be returned, got %d: %+v", len(got), got)
				}
				if got[0].Support != 2 {
					t.Fatalf("Support = %d, want 2", got[0].Support)
				}
				if keys := jsonKeys(t, got[0]); !slices.Equal(keys, []string{"score", "segments", "support"}) {
					t.Fatalf("candidate JSON keys = %v, want support, score and segments only: no kind is assigned", keys)
				}
				for _, segment := range got[0].Segments {
					if keys := jsonKeys(t, segment); !slices.Equal(keys, []string{"endSec", "itemId", "startSec"}) {
						t.Fatalf("segment JSON keys = %v, want itemId, startSec and endSec only", keys)
					}
				}
			})
		})
	}
}

func jsonKeys(t *testing.T, value any) []string {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %T: %v", value, err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("unmarshal %s: %v", raw, err)
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func TestScannerContract_SilentFrames(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.2 identical silent frames aligned at an offset yield no match", func(t *testing.T) {
				p := DefaultParams()
				a := episodeOf("ep-a", 30)
				b := episodeOf("ep-b", 35)
				for i := range 30 {
					a.Frames[i] = Frame{AtSec: float64(i) * scanHop, RMS: 0.1, Silent: true, Vector: signVector(1)}
				}
				for i := 5; i < 30; i++ {
					b.Frames[i] = Frame{AtSec: float64(i-5) * scanHop, RMS: 0.1, Silent: true, Vector: signVector(1)}
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b}); len(got) != 0 {
					t.Fatalf("expected silent frames never to match, got %+v", got)
				}
			})

			t.Run("scanner.scan.2 a silent frame at the +-1 alignment carrying a vector never supplies the matched cosine", func(t *testing.T) {
				p := DefaultParams()
				content := signVector(2)
				a := episodeOf("ep-a", 24)
				for i := range 24 {
					a.Frames[i] = frameAt(i, content)
				}
				// b alternates a near-orthogonal non-silent frame with a silent
				// frame carrying the matching vector, so every cosine over the
				// threshold would come from a Silent frame one step off the
				// nominal alignment.
				weak := make([]float32, 16)
				for i := range weak {
					weak[i] = -0.01
				}
				weak[1] = 1
				if cosine(content, weak) >= p.MinCosine {
					t.Fatalf("test fixture: cosine %v is not below %v", cosine(content, weak), p.MinCosine)
				}
				b := episodeOf("ep-b", 60)
				for k := 30; k < 54; k++ {
					if k%2 == 0 {
						b.Frames[k] = frameAt(k, weak)
						continue
					}
					b.Frames[k] = Frame{AtSec: float64(k) * scanHop, RMS: 0.1, Silent: true, Vector: content}
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b}); len(got) != 0 {
					t.Fatalf("expected no match whose cosine comes from a silent frame off the nominal alignment, got %+v", got)
				}
			})

			t.Run("scanner.scan.2 a fingerprint with no frames contributes no votes and no panic", func(t *testing.T) {
				p := DefaultParams()
				a := episodeOf("ep-a", 40)
				placeRun(&a, 0, runVectors(1, 12))
				empty := episodeOf("ep-b", 0)
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{a, empty}); len(got) != 0 {
					t.Fatalf("expected no candidate against an empty fingerprint, got %+v", got)
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{empty, empty}); len(got) != 0 {
					t.Fatalf("expected no candidate from two empty fingerprints, got %+v", got)
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{empty}); len(got) != 0 {
					t.Fatalf("expected no candidate from one empty fingerprint, got %+v", got)
				}
			})

			t.Run("scanner.scan.2 only silent frames in every episode yield no candidates", func(t *testing.T) {
				p := DefaultParams()
				episodes := []Fingerprint{episodeOf("ep-a", 20), episodeOf("ep-b", 20), episodeOf("ep-c", 20)}
				if got := mustScanner(t, impl, p).Scan(episodes); len(got) != 0 {
					t.Fatalf("expected no candidate when every frame is silent, got %+v", got)
				}
			})
		})
	}
}

func TestScannerContract_MinSupport(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.3 a run repeated inside one episode only yields no candidate", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 12)
				a := episodeOf("ep-a", 60)
				placeRun(&a, 0, content)
				placeRun(&a, 40, content)
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{a, episodeOf("ep-b", 60)}); len(got) != 0 {
					t.Fatalf("expected one episode never to count as support 2, got %+v", got)
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{a, a}); len(got) != 0 {
					t.Fatalf("expected one repeated fingerprint never to count as support 2, got %+v", got)
				}
			})

			t.Run("scanner.scan.3 a second episode sharing the run yields support 2 with both of the first episode's segments", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 12)
				a := episodeOf("ep-a", 60)
				placeRun(&a, 0, content)
				placeRun(&a, 40, content)
				b := episodeOf("ep-b", 120)
				placeRun(&b, 100, content)

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != 1 {
					t.Fatalf("expected one candidate, got %d: %+v", len(got), got)
				}
				if got[0].Support != 2 {
					t.Fatalf("Support = %d, want 2", got[0].Support)
				}
				if segments := segmentsOfItem(got[0], "ep-a"); len(segments) != 2 {
					t.Fatalf("expected both ep-a runs as segments, got %+v", segments)
				}
				if segments := segmentsOfItem(got[0], "ep-b"); len(segments) != 1 {
					t.Fatalf("expected one merged ep-b segment, got %+v", segments)
				}
			})
		})
	}
}

func TestScannerContract_Score(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.2 a run splits at the frames under the cosine threshold and scores the mean matched cosine", func(t *testing.T) {
				p := DefaultParams()
				a := episodeOf("ep-a", 26)
				b := episodeOf("ep-b", 26)
				for i := range 26 {
					a.Frames[i] = frameAt(i, signVector(i+1))
				}
				b.Frames[12] = frameAt(12, rotatedVector(a.Frames[12].Vector, 0.85))
				b.Frames[13] = frameAt(13, []float32{})
				for i := range 26 {
					if i == 12 || i == 13 {
						continue
					}
					b.Frames[i] = frameAt(i, rotatedVector(a.Frames[i].Vector, 0.95))
				}

				got := mustScanner(t, impl, p).Scan([]Fingerprint{a, b})
				if len(got) != 2 {
					t.Fatalf("expected the two 0.85 and zero length frames to split the run in two, got %d: %+v", len(got), got)
				}
				for i, candidate := range got {
					if math.IsNaN(candidate.Score) || math.Abs(candidate.Score-0.95) > 1e-4 {
						t.Fatalf("candidate %d: Score = %v, want the mean of the matched 0.95 cosines only", i, candidate.Score)
					}
					if candidate.Support != 2 {
						t.Fatalf("candidate %d: Support = %d, want 2", i, candidate.Support)
					}
				}
				if math.Abs(got[0].Segments[0].EndSec-3.25) > 1e-9 {
					t.Fatalf("first run ends at %v, want 3.25", got[0].Segments[0].EndSec)
				}
				if math.Abs(got[1].Segments[0].StartSec-3.5) > 1e-9 {
					t.Fatalf("second run starts at %v, want 3.5", got[1].Segments[0].StartSec)
				}
			})
		})
	}
}

func TestScannerContract_FewFingerprints(t *testing.T) {
	t.Parallel()
	for _, impl := range scannerImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("scanner.scan.3 fewer than two fingerprints yield no candidates and no panic", func(t *testing.T) {
				p := DefaultParams()
				content := runVectors(1, 12)
				only := episodeOf("ep-a", 60)
				placeRun(&only, 0, content)
				placeRun(&only, 40, content)
				if got := mustScanner(t, impl, p).Scan(nil); len(got) != 0 {
					t.Fatalf("expected no candidate from no fingerprints, got %+v", got)
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{}); len(got) != 0 {
					t.Fatalf("expected no candidate from an empty input, got %+v", got)
				}
				if got := mustScanner(t, impl, p).Scan([]Fingerprint{only}); len(got) != 0 {
					t.Fatalf("expected no candidate from one fingerprint, got %+v", got)
				}
			})
		})
	}
}
