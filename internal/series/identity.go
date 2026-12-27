package series

import (
	"time"

	"github.com/baalimago/kinoview/internal/model"
)

// Window selects the spans of a media file a scan decodes: the first HeadSec
// seconds and the last TailSec seconds. Both zero decodes the whole file.
type Window struct {
	HeadSec float64 `json:"headSec"`
	TailSec float64 `json:"tailSec"`
}

// Episode is one episode of a scan unit: the identity the fingerprint cache
// and the digest key on.
type Episode struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Season  int       `json:"season"`
	Episode int       `json:"episode"`
}

// ScanUnit is one season of one series: the unit the scanner, the skipper, the
// digest and every skippable write operate on. (R8)
type ScanUnit struct {
	ShowKey  string    `json:"showKey"` // normalized show name: trimmed, lower-cased
	ShowName string    `json:"showName"`
	Season   int       `json:"season"`
	Episodes []Episode `json:"episodes"`
}

// Params is the README series parameter table as a value: every number that
// can change a fingerprint, a scan or a digest. (S7)
type Params struct {
	FingerprintVersion   int     `json:"fingerprintVersion"`
	Window               Window  `json:"window"`
	FrameWindowSec       float64 `json:"frameWindowSec"` // audio window per frame
	HopSec               float64 `json:"hopSec"`         // distance between frames
	Bands                int     `json:"bands"`          // log-spaced 40-4000 Hz
	MinRMS               float64 `json:"minRms"`
	SampleRate           int     `json:"sampleRate"`
	NiceLevel            int     `json:"niceLevel"`
	ProbeMargin          float64 `json:"probeMargin"`
	MaxKeyOccurrences    int     `json:"maxKeyOccurrences"`
	MinVotes             int     `json:"minVotes"`
	MaxPeaks             int     `json:"maxPeaks"`
	PeakRadiusFrames     int     `json:"peakRadiusFrames"`
	MinCosine            float64 `json:"minCosine"`
	AlignToleranceFrames int     `json:"alignToleranceFrames"`
	MaxGapFrames         int     `json:"maxGapFrames"`
	SameEpisodeOverlap   float64 `json:"sameEpisodeOverlap"`
	MinDurationSec       float64 `json:"minDurationSec"`
	MinSupport           int     `json:"minSupport"`
	MaxCandidates        int     `json:"maxCandidates"`
	FrameWidth           int     `json:"frameWidth"`
	MaxFramesPerRender   int     `json:"maxFramesPerRender"`
}

// Group is the only series definition: the shows browser and the skipper read
// it. (R1)
type Group interface {
	// Series returns the library browser grouping: the shows, seasons and
	// episodes the shows page serves, in the pages order.
	//  (group.series.1) Non-video items and items the classifier marked as an
	//  extra belong to no show; everything else that parses as an episode does.
	//  (group.series.2) Shows are ordered by lower-cased name, seasons by
	//  number, episodes by number with ties in snapshot order. (S1)
	Series(items []model.Item) []model.ShowSeries

	// ScanUnits returns one unit per (show, season) that holds at least one
	// episode.
	//  (group.scanunits.1) Units are ordered by ShowKey then Season; the
	//  episodes of a unit by episode number then ID. (R1, R8)
	//  (group.scanunits.2) Each episode carries the snapshot item's ID, name,
	//  path, file size and mtime; the unit carries the trimmed show name and
	//  its lower-cased key. (R8)
	//  (group.scanunits.3) Every item Series places in a show season appears in
	//  exactly one unit, and no movie, extra or non-video item appears in any
	//  unit. (R1, S1)
	ScanUnits(items []model.Item) []ScanUnit
}

// DefaultParams returns the README series parameter defaults.
//
//	(defaultparams.1) Version 1; a 0.5 s audio window every 0.25 s; 16
//	log-spaced bands over 40-4000 Hz; min RMS 0.002; 8000 Hz at nice 19; head
//	window 480 s and tail window 240 s; probe margin 0.08; at most 16 key
//	occurrences; at least 3 votes; at most 8 peaks; an 8-frame peak radius;
//	min cosine 0.90; +-1 frame alignment; a 1-frame max gap; a 0.5 same-episode
//	overlap; 3.0 s min duration; support 2; 20 candidates; 480 px frames; 6
//	frames per render. (S7)
func DefaultParams() Params {
	return Params{
		FingerprintVersion:   1,
		Window:               Window{HeadSec: 480, TailSec: 240},
		FrameWindowSec:       0.5,
		HopSec:               0.25,
		Bands:                16,
		MinRMS:               0.002,
		SampleRate:           8000,
		NiceLevel:            19,
		ProbeMargin:          0.08,
		MaxKeyOccurrences:    16,
		MinVotes:             3,
		MaxPeaks:             8,
		PeakRadiusFrames:     8,
		MinCosine:            0.90,
		AlignToleranceFrames: 1,
		MaxGapFrames:         1,
		SameEpisodeOverlap:   0.5,
		MinDurationSec:       3.0,
		MinSupport:           2,
		MaxCandidates:        20,
		FrameWidth:           480,
		MaxFramesPerRender:   6,
	}
}

// ScanMode reports the scan mode the window selects: "full" when HeadSec and
// TailSec are both zero, "headtail" otherwise, and no other value. (S7)
//
//	(params.scanmode.1)
func (p Params) ScanMode() string {
	if p.Window.HeadSec == 0 && p.Window.TailSec == 0 {
		return "full"
	}
	return "headtail"
}

// Digest returns the canonical hash of the scan unit's annotation inputs: the
// unit key, season and episodes (sorted by ID, with size and mtime), the scan
// mode, the canonical form of every parameter in p, and skipperVersion.
//
//	(digest.1) Equal inputs return equal digests; any change in an episode ID,
//	size or mtime, in the show key or season, in any parameter value or in
//	skipperVersion returns a different digest. (S7)
//	(digest.2) The digest does not depend on the order of unit.Episodes.
//	(S7, R2)
func Digest(unit ScanUnit, p Params, skipperVersion int) string {
	return digestOf(unit, p, skipperVersion)
}

// NewGroup returns the Group implementation. (R1)
//
//	(newgroup.1)
func NewGroup() Group {
	return newGroup()
}
