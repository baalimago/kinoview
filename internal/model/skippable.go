package model

// SkippableKind is the kind of a skippable interval. The set is closed: the six
// kinds below and no other value. (K1, K5)
type SkippableKind string

const (
	SkippableRecap   SkippableKind = "recap"
	SkippableIntro   SkippableKind = "intro"
	SkippableCredits SkippableKind = "credits"
	SkippablePreview SkippableKind = "preview"
	SkippableBumper  SkippableKind = "bumper"
	SkippableOther   SkippableKind = "other"
)

// SkippableSegment is one half-open [StartSec, EndSec) interval of an episode
// with the kind the skipper gave it. (K1)
type SkippableSegment struct {
	StartSec float64       `json:"startSec"`
	EndSec   float64       `json:"endSec"`
	Kind     SkippableKind `json:"kind"`
}
