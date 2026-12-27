package series

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"time"
)

// digestEpisode is the part of one episode the digest hashes.
type digestEpisode struct {
	ID      string `json:"id"`
	Size    int64  `json:"size"`
	ModTime string `json:"modTime"`
}

// digestPayload is the canonical form of every annotation input.
type digestPayload struct {
	ShowKey        string          `json:"showKey"`
	Season         int             `json:"season"`
	Episodes       []digestEpisode `json:"episodes"`
	ScanMode       string          `json:"scanMode"`
	Params         Params          `json:"params"`
	SkipperVersion int             `json:"skipperVersion"`
}

func digestOf(unit ScanUnit, p Params, skipperVersion int) string {
	input := digestPayload{
		ShowKey:        unit.ShowKey,
		Season:         unit.Season,
		Episodes:       digestEpisodes(unit.Episodes),
		ScanMode:       p.ScanMode(),
		Params:         p,
		SkipperVersion: skipperVersion,
	}
	payload, err := json.Marshal(input)
	if err != nil {
		// json.Marshal of these value types cannot fail; an empty digest would
		// only be reachable through a future non-marshalable field.
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func digestEpisodes(episodes []Episode) []digestEpisode {
	out := make([]digestEpisode, 0, len(episodes))
	for _, ep := range episodes {
		out = append(out, digestEpisode{
			ID:      ep.ID,
			Size:    ep.Size,
			ModTime: canonicalModTime(ep.ModTime),
		})
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].ID != out[b].ID {
			return out[a].ID < out[b].ID
		}
		if out[a].Size != out[b].Size {
			return out[a].Size < out[b].Size
		}
		return out[a].ModTime < out[b].ModTime
	})
	return out
}

// canonicalModTime renders a modification time independently of its location,
// keeping sub-second precision so any mtime change alters the digest.
func canonicalModTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}
