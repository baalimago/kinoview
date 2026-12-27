package series

import (
	"math"
	"sort"
)

// CandidateSegment is one episode's interval of a repeated interval, in
// absolute media seconds.
type CandidateSegment struct {
	ItemID   string  `json:"itemId"`
	StartSec float64 `json:"startSec"`
	EndSec   float64 `json:"endSec"`
}

// Candidate is an interval the scanner found repeated in two or more episodes
// of one scan unit. It proves signal repetition, not skippability. (R6)
type Candidate struct {
	Support  int                `json:"support"`
	Score    float64            `json:"score"`
	Segments []CandidateSegment `json:"segments"` // ordered by ItemID
}

// Scanner finds the repeated intervals of one scan unit's episodes. It is
// pure, deterministic and independent of input order. (S3)
type Scanner interface {
	// Scan returns the candidates of the given fingerprints.
	//  (scanner.scan.1) Offsets are nominated by anchor votes: every
	//  non-silent frame of every episode pair (A, B) votes for j-i for the
	//  exact 16-bit sign key of a B frame and for each one-bit flip of a
	//  component whose absolute value is under ProbeMargin; a key occurring
	//  more than MaxKeyOccurrences times in B contributes no votes; local
	//  peaks at least PeakRadiusFrames apart with at least MinVotes votes are
	//  kept, at most MaxPeaks per pair. (S4)
	//  (scanner.scan.2) A nominated offset is verified by cosine at those
	//  offsets only: a frame matches when the best cosine over the +-1 frame
	//  alignment is at least MinCosine and neither frame is silent; contiguous
	//  runs allow MaxGapFrames gap frames, which extend neither the boundaries
	//  nor the duration or the score, and a run of at least MinDurationSec
	//  yields a match scored by the mean matched cosine. (S4)
	//  (scanner.scan.3) Matches are clustered across episodes and within one
	//  episode (two same-episode intervals link when their overlap is at least
	//  SameEpisodeOverlap of the shorter); a cluster of at least MinSupport
	//  distinct episodes yields one candidate whose segments are the merged
	//  overlapping intervals of each episode. (S4, R6)
	//  (scanner.scan.4) Candidates are ordered by Support then Score
	//  descending, ties broken by the first segment's ItemID then StartSec, and
	//  at most MaxCandidates are returned. (S3)
	//  (scanner.scan.5) The result is identical for equal input and independent
	//  of the order of the input fingerprints: no randomness, wall-clock time
	//  or map iteration order reaches it. (S3)
	//  (scanner.scan.6) The scanner assigns no kind and drops no candidate for
	//  being short: whether a repeat is skippable is the skipper's decision.
	//  (R6)
	Scan(fingerprints []Fingerprint) []Candidate
}

// NewScanner returns a Scanner that reads every threshold from params.
//
//	(newscanner.1) The same Params value always yields the same candidates.
//	(S3)
func NewScanner(params Params) Scanner {
	return &scanner{params: params}
}

const (
	// anchorBits is the width of an anchor key: one sign bit per audio band.
	anchorBits = 16
	// overlapEpsilon absorbs float rounding on the half-overlap boundary.
	overlapEpsilon = 1e-9
	// durationEpsilon absorbs float rounding on the min-duration boundary.
	durationEpsilon = 1e-9
)

// scanner is the pure Scanner implementation. It carries the parameters and no
// mutable state, so one instance serves concurrent scans. (S3)
type scanner struct {
	params Params
}

// Scan returns one candidate per cluster of repeated intervals shared by at
// least MinSupport episodes, ordered and capped.
//
//	(scanner.scan.1) (scanner.scan.2) (scanner.scan.3) (scanner.scan.4)
//	(scanner.scan.5) (scanner.scan.6)
func (s *scanner) Scan(fingerprints []Fingerprint) []Candidate {
	if s.params.MaxCandidates <= 0 {
		return nil
	}
	episodes := sortedFingerprints(fingerprints)
	if len(episodes) < 2 {
		return nil
	}
	matches := s.matchesOf(episodes)
	if len(matches) == 0 {
		return nil
	}
	candidates := s.candidatesOf(matches)
	sortCandidates(candidates)
	if len(candidates) > s.params.MaxCandidates {
		candidates = candidates[:s.params.MaxCandidates]
	}
	return candidates
}

// match is one verified repeated run between two episodes, in absolute media
// seconds.
type match struct {
	itemA        string
	itemB        string
	startA, endA float64
	startB, endB float64
	score        float64
}

// matchesOf verifies every nominated offset of every episode pair.
//
//	(scanner.scan.1) (scanner.scan.2)
func (s *scanner) matchesOf(episodes []Fingerprint) []match {
	var matches []match
	for a := range episodes {
		for b := a + 1; b < len(episodes); b++ {
			for _, offset := range s.nominateOffsets(episodes[a], episodes[b]) {
				matches = append(matches, s.verifyOffset(episodes[a], episodes[b], offset)...)
			}
		}
	}
	return matches
}

// nominateOffsets returns the peaks of the anchor-vote histogram of one
// episode pair: the frames of a vote for the offsets j-i at which b holds
// their key or a probed one-bit flip of it.
//
//	(scanner.scan.1)
func (s *scanner) nominateOffsets(a, b Fingerprint) []int {
	index := keyIndex(b.Frames)
	if len(index) == 0 {
		return nil
	}
	votes := map[int]int{}
	for i, frame := range a.Frames {
		if frame.Silent {
			continue
		}
		for _, key := range probeKeys(frame.Vector, s.params) {
			postings := index[key]
			if len(postings) == 0 || len(postings) > s.params.MaxKeyOccurrences {
				continue
			}
			for _, j := range postings {
				votes[j-i]++
			}
		}
	}
	return s.peaks(votes)
}

// keyIndex maps the exact sign key of every non-silent frame of b to the
// frame indices carrying it.
//
//	(scanner.scan.1)
func keyIndex(frames []Frame) map[int][]int {
	index := map[int][]int{}
	for j, frame := range frames {
		if frame.Silent {
			continue
		}
		key := anchorKey(frame.Vector)
		index[key] = append(index[key], j)
	}
	return index
}

// anchorKey is the 16-bit sign pattern of one frame vector: the bit of a band
// is set when its component is not negative, and stays clear when it is.
//
//	(scanner.scan.1)
func anchorKey(vector []float32) int {
	key := 0
	for i := range anchorBits {
		if i < len(vector) && vector[i] < 0 {
			continue
		}
		key |= 1 << i
	}
	return key
}

// probeKeys returns the exact anchor key of vector plus, for every component
// whose absolute value sits under ProbeMargin, the key with that one bit
// flipped.
//
//	(scanner.scan.1)
func probeKeys(vector []float32, p Params) []int {
	key := anchorKey(vector)
	keys := make([]int, 0, anchorBits+1)
	keys = append(keys, key)
	for i := 0; i < anchorBits && i < len(vector); i++ {
		if math.Abs(float64(vector[i])) < p.ProbeMargin {
			keys = append(keys, key^(1<<i))
		}
	}
	return keys
}

// peaks returns the local maxima of the vote histogram with at least MinVotes
// votes, at least PeakRadiusFrames apart, at most MaxPeaks, in ascending offset
// order.
//
//	(scanner.scan.1)
func (s *scanner) peaks(votes map[int]int) []int {
	if s.params.MaxPeaks <= 0 {
		return nil
	}
	type peak struct{ offset, votes int }
	peaks := make([]peak, 0, len(votes))
	for offset, count := range votes {
		if count < s.params.MinVotes {
			continue
		}
		if count <= votes[offset-1] || count < votes[offset+1] {
			continue
		}
		peaks = append(peaks, peak{offset: offset, votes: count})
	}
	sort.Slice(peaks, func(i, j int) bool {
		if peaks[i].votes != peaks[j].votes {
			return peaks[i].votes > peaks[j].votes
		}
		return peaks[i].offset < peaks[j].offset
	})
	kept := make([]int, 0, s.params.MaxPeaks)
	for _, candidate := range peaks {
		if len(kept) == s.params.MaxPeaks {
			break
		}
		if s.suppressedByAny(kept, candidate.offset) {
			continue
		}
		kept = append(kept, candidate.offset)
	}
	sort.Ints(kept)
	return kept
}

// suppressedByAny reports whether offset sits closer than PeakRadiusFrames to
// an already kept peak.
//
//	(scanner.scan.1)
func (s *scanner) suppressedByAny(kept []int, offset int) bool {
	if s.params.PeakRadiusFrames <= 0 {
		return false
	}
	for _, other := range kept {
		if absInt(offset-other) < s.params.PeakRadiusFrames {
			return true
		}
	}
	return false
}

// alignedRun is one contiguous stretch of matching frames, zero-based into the
// first episode, with the mean of its matched cosines.
type alignedRun struct {
	first, last int
	matched     int
	score       float64
}

// verifyOffset returns the runs of one nominated offset that last at least
// MinDurationSec, each scored by the mean matched cosine.
//
//	(scanner.scan.2)
func (s *scanner) verifyOffset(a, b Fingerprint, offset int) []match {
	runs := s.alignedRuns(a.Frames, b.Frames, offset)
	matches := make([]match, 0, len(runs))
	for _, run := range runs {
		if float64(run.matched)*s.params.HopSec+durationEpsilon < s.params.MinDurationSec {
			continue
		}
		matches = append(matches, match{
			itemA:  a.ItemID,
			itemB:  b.ItemID,
			startA: a.Frames[run.first].AtSec,
			endA:   a.Frames[run.last].AtSec + s.params.FrameWindowSec,
			startB: b.Frames[run.first+offset].AtSec,
			endB:   b.Frames[run.last+offset].AtSec + s.params.FrameWindowSec,
			score:  run.score,
		})
	}
	return matches
}

// alignedRuns walks the frames aligned at offset and returns the runs the
// longest allowed gap of non-matching frames does not split. Gap frames extend
// neither the boundaries nor the duration nor the score.
//
//	(scanner.scan.2)
func (s *scanner) alignedRuns(a, b []Frame, offset int) []alignedRun {
	start := max(0, -offset)
	end := min(len(a), len(b)-offset)
	var (
		runs    []alignedRun
		current alignedRun
		total   float64
		gap     int
	)
	current.first = -1
	for i := start; i < end; i++ {
		matchedCosine, ok := s.frameMatch(a, b, i, offset)
		if ok {
			if current.first < 0 {
				current.first = i
				total = 0
			}
			current.last = i
			current.matched++
			total += matchedCosine
			current.score = total / float64(current.matched)
			gap = 0
			continue
		}
		if current.first < 0 {
			continue
		}
		gap++
		if gap > s.params.MaxGapFrames {
			runs = append(runs, current)
			current = alignedRun{first: -1}
			gap = 0
		}
	}
	if current.first >= 0 {
		runs = append(runs, current)
	}
	return runs
}

// frameMatch returns the best cosine of a[i] against the frames of b within
// the alignment tolerance of the offset and whether that cosine clears
// MinCosine with neither aligned frame silent.
//
//	(scanner.scan.2)
func (s *scanner) frameMatch(a, b []Frame, i, offset int) (float64, bool) {
	j := i + offset
	if j < 0 || j >= len(b) {
		return 0, false
	}
	if a[i].Silent {
		return 0, false
	}
	best := math.Inf(-1)
	for d := -s.params.AlignToleranceFrames; d <= s.params.AlignToleranceFrames; d++ {
		k := j + d
		if k < 0 || k >= len(b) {
			continue
		}
		if b[k].Silent {
			continue
		}
		if c := cosine(a[i].Vector, b[k].Vector); c > best {
			best = c
		}
	}
	if math.IsInf(best, -1) {
		return 0, false
	}
	return best, best >= s.params.MinCosine
}

// cosine returns the cosine of two band vectors. A vector with no components,
// a mismatched length or a zero norm yields 0, never NaN.
//
//	(scanner.scan.2)
func cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	dot, normA, normB := 0.0, 0.0, 0.0
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		dot += x * y
		normA += x * x
		normB += y * y
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		return 0
	}
	c := dot / denom
	if math.IsNaN(c) {
		return 0
	}
	return c
}

// interval is one episode's stretch of a match, before clustering.
type interval struct {
	itemID     string
	start, end float64
	match      int
}

// candidatesOf clusters the matches across episodes and within one episode and
// turns every cluster of at least MinSupport episodes into one candidate.
//
//	(scanner.scan.3)
func (s *scanner) candidatesOf(matches []match) []Candidate {
	intervals := intervalsOf(matches)
	links := newUnionFind(len(intervals))
	for i := 0; i+1 < len(intervals); i += 2 {
		links.union(i, i+1)
	}
	s.linkSameEpisode(intervals, links)
	components := links.components()
	candidates := make([]Candidate, 0, len(components))
	for _, component := range components {
		if candidate, ok := s.candidateOf(matches, intervals, component); ok {
			candidates = append(candidates, candidate)
		}
	}
	return candidates
}

// intervalsOf returns the two episode intervals of every match, adjacent.
//
//	(scanner.scan.3)
func intervalsOf(matches []match) []interval {
	intervals := make([]interval, 0, 2*len(matches))
	for i, m := range matches {
		intervals = append(intervals,
			interval{itemID: m.itemA, start: m.startA, end: m.endA, match: i},
			interval{itemID: m.itemB, start: m.startB, end: m.endB, match: i},
		)
	}
	return intervals
}

// linkSameEpisode links the intervals two matches contribute to one episode
// when their overlap reaches SameEpisodeOverlap of the shorter.
//
//	(scanner.scan.3)
func (s *scanner) linkSameEpisode(intervals []interval, links *unionFind) {
	byItem := map[string][]int{}
	for i, iv := range intervals {
		byItem[iv.itemID] = append(byItem[iv.itemID], i)
	}
	for _, indices := range byItem {
		sort.Slice(indices, func(i, j int) bool {
			a, b := intervals[indices[i]], intervals[indices[j]]
			if a.start != b.start {
				return a.start < b.start
			}
			return a.end < b.end
		})
		for i := range indices {
			for j := i + 1; j < len(indices); j++ {
				first, second := intervals[indices[i]], intervals[indices[j]]
				if second.start >= first.end {
					break
				}
				if s.linked(first, second) {
					links.union(indices[i], indices[j])
				}
			}
		}
	}
}

// linked reports whether two intervals of one episode overlap by at least
// SameEpisodeOverlap of the shorter.
//
//	(scanner.scan.3)
func (s *scanner) linked(a, b interval) bool {
	overlap := math.Min(a.end, b.end) - math.Max(a.start, b.start)
	if overlap <= 0 {
		return false
	}
	shorter := math.Min(a.end-a.start, b.end-b.start)
	if shorter <= 0 {
		return false
	}
	return overlap+overlapEpsilon >= s.params.SameEpisodeOverlap*shorter
}

// candidateOf turns one cluster into a candidate, or reports false when the
// cluster spans fewer than MinSupport distinct episodes.
//
//	(scanner.scan.3)
func (s *scanner) candidateOf(matches []match, intervals []interval, component []int) (Candidate, bool) {
	byItem := map[string][]interval{}
	matchIndices := map[int]struct{}{}
	for _, index := range component {
		iv := intervals[index]
		byItem[iv.itemID] = append(byItem[iv.itemID], iv)
		matchIndices[iv.match] = struct{}{}
	}
	if len(byItem) < s.params.MinSupport {
		return Candidate{}, false
	}
	segments := make([]CandidateSegment, 0, len(byItem))
	for _, itemID := range sortedItemIDs(byItem) {
		for _, merged := range s.mergeIntervals(byItem[itemID]) {
			segments = append(segments, CandidateSegment{
				ItemID:   itemID,
				StartSec: merged.start,
				EndSec:   merged.end,
			})
		}
	}
	return Candidate{
		Support:  len(byItem),
		Score:    meanScore(matches, matchIndices),
		Segments: segments,
	}, true
}

// sortedItemIDs returns the episode ids of byItem in ascending order.
//
//	(scanner.scan.3) (scanner.scan.5)
func sortedItemIDs(byItem map[string][]interval) []string {
	ids := make([]string, 0, len(byItem))
	for id := range byItem {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// mergeIntervals merges the overlapping intervals of one episode into its
// candidate segments, in ascending start order.
//
//	(scanner.scan.3)
func (s *scanner) mergeIntervals(intervals []interval) []interval {
	if len(intervals) == 0 {
		return nil
	}
	ordered := append([]interval(nil), intervals...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].start != ordered[j].start {
			return ordered[i].start < ordered[j].start
		}
		return ordered[i].end < ordered[j].end
	})
	merged := make([]interval, 0, len(ordered))
	current := ordered[0]
	for _, next := range ordered[1:] {
		if s.linked(current, next) {
			current = interval{
				itemID: current.itemID,
				start:  math.Min(current.start, next.start),
				end:    math.Max(current.end, next.end),
			}
			continue
		}
		merged = append(merged, current)
		current = next
	}
	return append(merged, current)
}

// meanScore returns the mean score of the matches a cluster holds, summed in
// match order so float rounding never reorders the result.
//
//	(scanner.scan.3) (scanner.scan.5)
func meanScore(matches []match, indices map[int]struct{}) float64 {
	if len(indices) == 0 {
		return 0
	}
	ordered := make([]int, 0, len(indices))
	for index := range indices {
		ordered = append(ordered, index)
	}
	sort.Ints(ordered)
	total := 0.0
	for _, index := range ordered {
		total += matches[index].score
	}
	return total / float64(len(ordered))
}

// sortCandidates orders the candidates by support then score descending, ties
// broken by the first segment's ItemID then StartSec.
//
//	(scanner.scan.4)
func sortCandidates(candidates []Candidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.Support != b.Support {
			return a.Support > b.Support
		}
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if len(a.Segments) == 0 || len(b.Segments) == 0 {
			return len(a.Segments) > len(b.Segments)
		}
		if a.Segments[0].ItemID != b.Segments[0].ItemID {
			return a.Segments[0].ItemID < b.Segments[0].ItemID
		}
		return a.Segments[0].StartSec < b.Segments[0].StartSec
	})
}

// sortedFingerprints returns the episodes in a total canonical order, so the
// result never depends on the order of the input.
//
//	(scanner.scan.5)
func sortedFingerprints(fingerprints []Fingerprint) []Fingerprint {
	ordered := append([]Fingerprint(nil), fingerprints...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return fingerprintLess(ordered[i], ordered[j])
	})
	return ordered
}

// fingerprintLess is a total order over fingerprints: item id, file identity,
// version, window, then the frames themselves.
//
//	(scanner.scan.5)
func fingerprintLess(a, b Fingerprint) bool {
	switch {
	case a.ItemID != b.ItemID:
		return a.ItemID < b.ItemID
	case a.Size != b.Size:
		return a.Size < b.Size
	case !a.ModTime.Equal(b.ModTime):
		return a.ModTime.Before(b.ModTime)
	case a.Version != b.Version:
		return a.Version < b.Version
	case a.Window != b.Window:
		if a.Window.HeadSec != b.Window.HeadSec {
			return a.Window.HeadSec < b.Window.HeadSec
		}
		return a.Window.TailSec < b.Window.TailSec
	case len(a.Frames) != len(b.Frames):
		return len(a.Frames) < len(b.Frames)
	}
	for i := range a.Frames {
		if less, equal := frameLess(a.Frames[i], b.Frames[i]); !equal {
			return less
		}
	}
	return false
}

// frameLess compares two frames of one timeline.
//
//	(scanner.scan.5)
func frameLess(a, b Frame) (less, equal bool) {
	switch {
	case a.AtSec != b.AtSec:
		return a.AtSec < b.AtSec, false
	case a.Silent != b.Silent:
		return !a.Silent && b.Silent, false
	case a.RMS != b.RMS:
		return a.RMS < b.RMS, false
	case len(a.Vector) != len(b.Vector):
		return len(a.Vector) < len(b.Vector), false
	}
	for i := range a.Vector {
		if a.Vector[i] != b.Vector[i] {
			return a.Vector[i] < b.Vector[i], false
		}
	}
	return false, true
}

// unionFind is the disjoint-set structure the match clustering links into.
type unionFind struct {
	parent []int
}

func newUnionFind(n int) *unionFind {
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	return &unionFind{parent: parent}
}

func (u *unionFind) find(i int) int {
	for u.parent[i] != i {
		u.parent[i] = u.parent[u.parent[i]]
		i = u.parent[i]
	}
	return i
}

func (u *unionFind) union(i, j int) {
	ri, rj := u.find(i), u.find(j)
	if ri == rj {
		return
	}
	if ri < rj {
		u.parent[rj] = ri
		return
	}
	u.parent[ri] = rj
}

// components returns the members of every disjoint set, the sets and their
// members in ascending index order.
func (u *unionFind) components() [][]int {
	byRoot := map[int][]int{}
	for i := range u.parent {
		root := u.find(i)
		byRoot[root] = append(byRoot[root], i)
	}
	roots := make([]int, 0, len(byRoot))
	for root := range byRoot {
		roots = append(roots, root)
	}
	sort.Ints(roots)
	components := make([][]int, 0, len(roots))
	for _, root := range roots {
		components = append(components, byRoot[root])
	}
	return components
}

// absInt returns the absolute value of i.
func absInt(i int) int {
	if i < 0 {
		return -i
	}
	return i
}
