package series

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/baalimago/kinoview/internal/model"
)

// showPattern is one file name pattern for a show episode. hasSeason is false
// for patterns that carry only an episode number (season 1).
type showPattern struct {
	re        *regexp.Regexp
	hasSeason bool
}

var showPatterns = []showPattern{
	{re: regexp.MustCompile(`(?i)^(.+?)[.\s\-_]*[Ss](\d{1,2})[Ee](\d{1,3})`), hasSeason: true},
	{re: regexp.MustCompile(`(?i)^(.+?)[.\s\-_]+(\d{1,2})[xX](\d{1,3})`), hasSeason: true},
	{re: regexp.MustCompile(`(?i)^(.+?)[.\s\-_]*Season[.\s\-_]*(\d{1,2})[.\s\-_]*Episode[.\s\-_]*(\d{1,3})`), hasSeason: true},
	{re: regexp.MustCompile(`(?i)^(.+?)[.\s\-_]*[Ee](\d{1,3})`), hasSeason: false},
}

type group struct{}

func newGroup() Group {
	return group{}
}

// Series groups the episodes of the library into shows and seasons.
func (group) Series(items []model.Item) []model.ShowSeries {
	builder := newSeriesBuilder()
	for _, item := range items {
		builder.add(item)
	}
	return builder.shows()
}

// ScanUnits returns one unit per show season, built from the same grouping the
// shows page serves.
func (g group) ScanUnits(items []model.Item) []ScanUnit {
	shows := g.Series(items)
	units := make([]ScanUnit, 0, len(shows))
	for _, show := range shows {
		showName := strings.TrimSpace(show.Name)
		showKey := strings.ToLower(showName)
		for _, season := range show.Seasons {
			unit := ScanUnit{
				ShowKey:  showKey,
				ShowName: showName,
				Season:   season.Season,
				Episodes: make([]Episode, 0, len(season.Episodes)),
			}
			for _, ep := range season.Episodes {
				unit.Episodes = append(unit.Episodes, Episode{
					ID:      ep.Item.ID,
					Name:    ep.Item.Name,
					Path:    ep.Item.Path,
					Size:    ep.Item.Size,
					ModTime: ep.Item.ModTime,
					Season:  ep.Season,
					Episode: ep.Episode,
				})
			}
			sortEpisodes(unit.Episodes)
			units = append(units, unit)
		}
	}
	sortUnits(units)
	return units
}

func sortEpisodes(episodes []Episode) {
	sort.SliceStable(episodes, func(a, b int) bool {
		if episodes[a].Episode != episodes[b].Episode {
			return episodes[a].Episode < episodes[b].Episode
		}
		return episodes[a].ID < episodes[b].ID
	})
}

func sortUnits(units []ScanUnit) {
	sort.SliceStable(units, func(a, b int) bool {
		if units[a].ShowKey != units[b].ShowKey {
			return units[a].ShowKey < units[b].ShowKey
		}
		return units[a].Season < units[b].Season
	})
}

// seriesBuilder accumulates episodes into their show and season while keeping
// the order the shows were first seen.
type seriesBuilder struct {
	byKey map[string]*model.ShowSeries
	order []string
}

func newSeriesBuilder() *seriesBuilder {
	return &seriesBuilder{byKey: make(map[string]*model.ShowSeries)}
}

// shows returns the grouped shows ordered by lower-cased name.
func (b *seriesBuilder) shows() []model.ShowSeries {
	shows := make([]model.ShowSeries, 0, len(b.order))
	for _, key := range b.order {
		shows = append(shows, *b.byKey[key])
	}
	sort.Slice(shows, func(a, c int) bool {
		return strings.ToLower(shows[a].Name) < strings.ToLower(shows[c].Name)
	})
	return shows
}

// add places one item into its show and season. Items that are not episodes
// are ignored: they belong to no show.
func (b *seriesBuilder) add(item model.Item) {
	if !strings.Contains(item.MIMEType, "video") {
		return
	}
	if isExtra(item) {
		return
	}
	showName, season, episode, ok := showMetadata(item)
	if !ok {
		return
	}
	show := b.show(showName)
	show.Seasons = addEpisode(show.Seasons, model.ShowEpisode{
		Item:     item,
		ShowName: showName,
		Season:   season,
		Episode:  episode,
	})
}

// show returns the show for the name, creating it on first sight.
func (b *seriesBuilder) show(name string) *model.ShowSeries {
	key := strings.ToLower(strings.TrimSpace(name))
	show, exists := b.byKey[key]
	if exists {
		return show
	}
	show = &model.ShowSeries{Name: name, Seasons: []model.ShowSeason{}}
	b.byKey[key] = show
	b.order = append(b.order, key)
	return show
}

// addEpisode inserts the episode into its season, keeping the seasons ordered
// by number and the episodes by episode number.
func addEpisode(seasons []model.ShowSeason, ep model.ShowEpisode) []model.ShowSeason {
	for idx := range seasons {
		if seasons[idx].Season != ep.Season {
			continue
		}
		seasons[idx].Episodes = insertEpisode(seasons[idx].Episodes, ep)
		return seasons
	}
	seasons = append(seasons, model.ShowSeason{Season: ep.Season, Episodes: []model.ShowEpisode{ep}})
	sort.Slice(seasons, func(a, b int) bool { return seasons[a].Season < seasons[b].Season })
	return seasons
}

func insertEpisode(episodes []model.ShowEpisode, ep model.ShowEpisode) []model.ShowEpisode {
	episodes = append(episodes, ep)
	sort.SliceStable(episodes, func(a, b int) bool { return episodes[a].Episode < episodes[b].Episode })
	return episodes
}

// isExtra reports whether the classifier filed the item as a bonus feature of a
// series rather than a show or a movie of its own.
func isExtra(item model.Item) bool {
	return metadataString(metadataFields(item.Metadata), "extra_to") != ""
}

// showMetadata extracts show name, season and episode.
// Strategy:
//  1. If Metadata has season+episode -> use those, and extract show name from filename.
//  2. Fallback: filename regex for everything.
func showMetadata(item model.Item) (showName string, season int, episode int, ok bool) {
	if season, episode, hasMeta := seasonEpisodeFromMetadata(item.Metadata); hasMeta {
		if name := showNameFromPath(item.Path); name != "" {
			return name, season, episode, true
		}
	}
	name := showNameFromPath(item.Path)
	if name == "" {
		return "", 0, 0, false
	}
	season, episode, ok = positionFromPath(item.Path)
	if !ok {
		return "", 0, 0, false
	}
	return name, season, episode, true
}

func seasonEpisodeFromMetadata(raw *json.RawMessage) (season int, episode int, ok bool) {
	md := metadataFields(raw)
	if md == nil {
		return 0, 0, false
	}
	season = metadataPosition(md, "season")
	episode = metadataPosition(md, "episode")
	if season > 0 && episode > 0 {
		return season, episode, true
	}
	return 0, 0, false
}

func metadataFields(raw *json.RawMessage) map[string]any {
	if raw == nil {
		return nil
	}
	var md map[string]any
	if err := json.Unmarshal(*raw, &md); err != nil {
		return nil
	}
	return md
}

func metadataPosition(md map[string]any, key string) int {
	switch v := md[key].(type) {
	case float64:
		return int(v)
	case string:
		n, _ := strconv.Atoi(v)
		return n
	default:
		return 0
	}
}

func metadataString(md map[string]any, key string) string {
	switch v := md[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return ""
	}
}

func normalizedStem(path string) string {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	stem = strings.ReplaceAll(stem, ".", " ")
	stem = strings.ReplaceAll(stem, "_", " ")
	return stem
}

func showNameFromPath(path string) string {
	stem := normalizedStem(path)
	for _, pattern := range showPatterns {
		matches := pattern.re.FindStringSubmatch(stem)
		if len(matches) >= 2 {
			return strings.TrimSpace(matches[1])
		}
	}
	return ""
}

func positionFromPath(path string) (season int, episode int, ok bool) {
	stem := normalizedStem(path)
	for _, pattern := range showPatterns {
		matches := pattern.re.FindStringSubmatch(stem)
		if pattern.hasSeason && len(matches) >= 4 {
			season, _ = strconv.Atoi(matches[2])
			episode, _ = strconv.Atoi(matches[3])
			if season > 0 && episode > 0 {
				return season, episode, true
			}
			continue
		}
		if !pattern.hasSeason && len(matches) >= 3 {
			episode, _ = strconv.Atoi(matches[2])
			if episode > 0 {
				return 1, episode, true
			}
		}
	}
	return 0, 0, false
}
