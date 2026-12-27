package series

import (
	"encoding/json"
	"path"
	"reflect"
	"testing"
	"time"

	"github.com/baalimago/kinoview/internal/model"
)

// contractImpl is one implementation of the series contract. Every contract
// test runs against each implementation, including fakes.
type contractImpl struct {
	name   string
	group  Group
	digest func(ScanUnit, Params, int) string
}

func contractImplementations() []contractImpl {
	return []contractImpl{
		{name: "NewGroup", group: NewGroup(), digest: Digest},
	}
}

func videoItem(id, itemPath string) model.Item {
	return model.Item{
		ID:       id,
		Name:     path.Base(itemPath),
		Path:     itemPath,
		MIMEType: "video/x-matroska",
	}
}

func TestGroupContract_Series(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.series.1 groups two shows by lower-cased name, seasons and episodes by number, and excludes extras, movies and images", func(t *testing.T) {
				extra := json.RawMessage(`{"name":"Bonus","showName":"Stargate SG-1","season":1,"episode":9,"extra_to":"Stargate SG-1"}`)
				extraItem := videoItem("extra", "/media/Stargate.SG-1.S01E09.Bonus.mkv")
				extraItem.Metadata = &extra
				items := []model.Item{
					videoItem("sg2", "/media/Stargate.SG-1.S02E01.mkv"),
					videoItem("sg12", "/media/Stargate.SG-1.S01E02.mkv"),
					videoItem("sg11", "/media/Stargate.SG-1.S01E01.mkv"),
					videoItem("office", "/media/The.Office.S03E05.mkv"),
					extraItem,
					videoItem("movie", "/media/Shutter.Island.2010.mkv"),
					{ID: "image", Name: "cover.jpg", Path: "/media/cover.jpg", MIMEType: "image/jpeg"},
				}

				shows := impl.group.Series(items)
				if len(shows) != 2 {
					t.Fatalf("expected 2 shows, got %d: %+v", len(shows), shows)
				}
				if shows[0].Name != "Stargate SG-1" || shows[1].Name != "The Office" {
					t.Fatalf("expected shows ordered by lower-cased name, got %q, %q", shows[0].Name, shows[1].Name)
				}
				if got := seasonNumbers(shows[0]); !reflect.DeepEqual(got, []int{1, 2}) {
					t.Fatalf("expected Stargate seasons [1 2], got %v", got)
				}
				if got := episodeNumbers(shows[0].Seasons[0]); !reflect.DeepEqual(got, []int{1, 2}) {
					t.Fatalf("expected Stargate season 1 episodes [1 2], got %v", got)
				}
				if got := episodeNumbers(shows[1].Seasons[0]); !reflect.DeepEqual(got, []int{5}) {
					t.Fatalf("expected The Office season 3 episodes [5], got %v", got)
				}
				for _, show := range shows {
					for _, season := range show.Seasons {
						for _, ep := range season.Episodes {
							if ep.ID == "extra" || ep.ID == "movie" || ep.ID == "image" {
								t.Fatalf("item %q must not appear in a show", ep.ID)
							}
							if ep.MIMEType != "video/x-matroska" {
								t.Fatalf("non-video item %q in show", ep.ID)
							}
						}
					}
				}
			})

			t.Run("group.series.1 an item with no season or episode is in no show", func(t *testing.T) {
				noPosition := json.RawMessage(`{"name":"Unpositioned"}`)
				item := videoItem("unpositioned", "/media/random_video.mkv")
				item.Metadata = &noPosition
				if shows := impl.group.Series([]model.Item{item}); len(shows) != 0 {
					t.Fatalf("expected no show for an item without a season or episode, got %+v", shows)
				}
			})

			t.Run("group.series.1 malformed metadata is treated as absent and the file name decides", func(t *testing.T) {
				malformed := json.RawMessage(`{"season":`)
				item := videoItem("malformed", "/media/Malformed.Show.S01E02.mkv")
				item.Metadata = &malformed
				shows := impl.group.Series([]model.Item{item})
				if len(shows) != 1 {
					t.Fatalf("expected 1 show from the file name, got %d: %+v", len(shows), shows)
				}
				if shows[0].Name != "Malformed Show" {
					t.Fatalf("expected show 'Malformed Show', got %q", shows[0].Name)
				}
				if len(shows[0].Seasons) != 1 || shows[0].Seasons[0].Season != 1 {
					t.Fatalf("expected season 1, got %+v", shows[0].Seasons)
				}
				eps := shows[0].Seasons[0].Episodes
				if len(eps) != 1 || eps[0].Episode != 2 {
					t.Fatalf("expected episode 2, got %+v", eps)
				}
			})
		})
	}
}

func TestGroupContract_SeriesOrder(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.series.2 episodes are ordered by number with ties in snapshot order", func(t *testing.T) {
				items := []model.Item{
					videoItem("e2", "/media/Order.Show.S01E02.mkv"),
					videoItem("z", "/media/Order.Show.S01E01.alpha.mkv"),
					videoItem("a", "/media/Order.Show.S01E01.beta.mkv"),
				}
				shows := impl.group.Series(items)
				if len(shows) != 1 || len(shows[0].Seasons) != 1 {
					t.Fatalf("expected one show with one season, got %+v", shows)
				}
				eps := shows[0].Seasons[0].Episodes
				if got := episodeNumbers(shows[0].Seasons[0]); !reflect.DeepEqual(got, []int{1, 1, 2}) {
					t.Fatalf("expected episodes [1 1 2], got %v", got)
				}
				if eps[0].ID != "z" || eps[1].ID != "a" {
					t.Fatalf("expected the tied pair in snapshot order z then a, got %q then %q", eps[0].ID, eps[1].ID)
				}
			})
		})
	}
}

func TestGroupContract_ScanUnits(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.scanunits.1 units are ordered by ShowKey then Season and episodes by number", func(t *testing.T) {
				items := []model.Item{
					videoItem("s2e3", "/media/Show.S02E03.mkv"),
					videoItem("s1e3", "/media/Show.S01E03.mkv"),
					videoItem("s2e1", "/media/Show.S02E01.mkv"),
					videoItem("s1e1", "/media/Show.S01E01.mkv"),
				}
				units := impl.group.ScanUnits(items)
				if len(units) != 2 {
					t.Fatalf("expected 2 units (one per season), got %d: %+v", len(units), units)
				}
				if units[0].ShowKey != "show" || units[0].Season != 1 {
					t.Fatalf("expected unit (show, 1) first, got (%q, %d)", units[0].ShowKey, units[0].Season)
				}
				if units[1].ShowKey != "show" || units[1].Season != 2 {
					t.Fatalf("expected unit (show, 2) second, got (%q, %d)", units[1].ShowKey, units[1].Season)
				}
				if got := unitEpisodeNumbers(units[0]); !reflect.DeepEqual(got, []int{1, 3}) {
					t.Fatalf("expected season 1 episodes [1 3], got %v", got)
				}
				if got := unitEpisodeNumbers(units[1]); !reflect.DeepEqual(got, []int{1, 3}) {
					t.Fatalf("expected season 2 episodes [1 3], got %v", got)
				}
			})

			t.Run("group.scanunits.1 two items sharing show, season and episode number stay in one unit ordered by ID", func(t *testing.T) {
				items := []model.Item{
					videoItem("z", "/media/Tie.Show.S01E01.zed.mkv"),
					videoItem("a", "/media/Tie.Show.S01E01.alpha.mkv"),
				}
				units := impl.group.ScanUnits(items)
				if len(units) != 1 {
					t.Fatalf("expected one unit, got %d: %+v", len(units), units)
				}
				eps := units[0].Episodes
				if len(eps) != 2 {
					t.Fatalf("expected both tied episodes in the unit, got %+v", eps)
				}
				if eps[0].ID != "a" || eps[1].ID != "z" {
					t.Fatalf("expected episodes ordered by ID a then z, got %q then %q", eps[0].ID, eps[1].ID)
				}
			})
		})
	}
}

func TestGroupContract_ScanUnitsPartition(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.scanunits.3 the episodes of Series equal the episodes of ScanUnits", func(t *testing.T) {
				extra := json.RawMessage(`{"name":"Bonus","extra_to":"Stargate SG-1"}`)
				extraItem := videoItem("extra", "/media/Stargate.SG-1.S01E09.Bonus.mkv")
				extraItem.Metadata = &extra
				items := []model.Item{
					videoItem("e1", "/media/Stargate.SG-1.S01E01.mkv"),
					videoItem("e2", "/media/Stargate.SG-1.S01E02.mkv"),
					videoItem("e3", "/media/Stargate.SG-1.S02E01.mkv"),
					extraItem,
					videoItem("movie", "/media/Shutter.Island.2010.mkv"),
					{ID: "image", Name: "cover.jpg", Path: "/media/cover.jpg", MIMEType: "image/jpeg"},
				}

				showIDs := map[string]int{}
				for _, show := range impl.group.Series(items) {
					for _, season := range show.Seasons {
						for _, ep := range season.Episodes {
							showIDs[ep.ID]++
						}
					}
				}
				unitIDs := map[string]int{}
				for _, unit := range impl.group.ScanUnits(items) {
					for _, ep := range unit.Episodes {
						unitIDs[ep.ID]++
					}
				}
				if !reflect.DeepEqual(showIDs, unitIDs) {
					t.Fatalf("expected Series episodes %v to equal ScanUnits episodes %v", showIDs, unitIDs)
				}
				for id, count := range unitIDs {
					if count != 1 {
						t.Fatalf("episode %q appears %d times, want exactly 1", id, count)
					}
				}
				for _, excluded := range []string{"extra", "movie", "image"} {
					if _, ok := unitIDs[excluded]; ok {
						t.Fatalf("%q must not appear in any unit", excluded)
					}
				}
			})
		})
	}
}

func TestGroupContract_EpisodeIdentity(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.scanunits.2 each episode carries the snapshot item's identity without statting the path", func(t *testing.T) {
				modTime := time.Date(2021, 5, 6, 7, 8, 9, 10, time.UTC)
				itemPath := "/no/such/path/ Stargate SG-1 S01E01.mkv"
				item := model.Item{
					ID:       "ep-id",
					Name:     " Stargate SG-1 S01E01.mkv",
					Path:     itemPath,
					MIMEType: "video/x-matroska",
					Size:     1234,
					ModTime:  modTime,
				}

				units := impl.group.ScanUnits([]model.Item{item})
				if len(units) != 1 {
					t.Fatalf("expected 1 unit, got %d: %+v", len(units), units)
				}
				unit := units[0]
				if unit.ShowName != "Stargate SG-1" {
					t.Fatalf("expected trimmed show name 'Stargate SG-1', got %q", unit.ShowName)
				}
				if unit.ShowKey != "stargate sg-1" {
					t.Fatalf("expected lower-cased show key 'stargate sg-1', got %q", unit.ShowKey)
				}
				if len(unit.Episodes) != 1 {
					t.Fatalf("expected 1 episode, got %+v", unit.Episodes)
				}
				ep := unit.Episodes[0]
				if ep.ID != "ep-id" {
					t.Fatalf("expected ID 'ep-id', got %q", ep.ID)
				}
				if ep.Name != item.Name {
					t.Fatalf("expected name %q, got %q", item.Name, ep.Name)
				}
				if ep.Path != itemPath {
					t.Fatalf("expected path %q, got %q", itemPath, ep.Path)
				}
				if ep.Size != 1234 {
					t.Fatalf("expected size 1234 from the snapshot item, got %d", ep.Size)
				}
				if !ep.ModTime.Equal(modTime) {
					t.Fatalf("expected modtime %v from the snapshot item, got %v", modTime, ep.ModTime)
				}
				if ep.Season != 1 || ep.Episode != 1 {
					t.Fatalf("expected season 1 episode 1, got s%de%d", ep.Season, ep.Episode)
				}
			})
		})
	}
}

func TestGroupContract_ShowKey(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("group.scanunits.2 show names differing only in case and padding share one key and one unit", func(t *testing.T) {
				items := []model.Item{
					videoItem("a", "/media/Stargate.SG-1.S01E01.mkv"),
					videoItem("b", "/media/ stargate sg-1 S01E02.mkv"),
				}
				shows := impl.group.Series(items)
				if len(shows) != 1 {
					t.Fatalf("expected one show for one key, got %d: %+v", len(shows), shows)
				}
				units := impl.group.ScanUnits(items)
				if len(units) != 1 {
					t.Fatalf("expected one unit for one key and season, got %d: %+v", len(units), units)
				}
				if units[0].ShowKey != "stargate sg-1" {
					t.Fatalf("expected ShowKey 'stargate sg-1', got %q", units[0].ShowKey)
				}
				if units[0].ShowName != "Stargate SG-1" {
					t.Fatalf("expected the first seen trimmed show name, got %q", units[0].ShowName)
				}
				if len(units[0].Episodes) != 2 {
					t.Fatalf("expected both episodes in the unit, got %+v", units[0].Episodes)
				}
			})
		})
	}
}

func sampleScanUnit() ScanUnit {
	base := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	return ScanUnit{
		ShowKey:  "stargate sg-1",
		ShowName: "Stargate SG-1",
		Season:   1,
		Episodes: []Episode{
			{
				ID:      "ep1",
				Name:    "Stargate.SG-1.S01E01.mkv",
				Path:    "/media/Stargate.SG-1.S01E01.mkv",
				Size:    100,
				ModTime: base,
				Season:  1,
				Episode: 1,
			},
			{
				ID:      "ep2",
				Name:    "Stargate.SG-1.S01E02.mkv",
				Path:    "/media/Stargate.SG-1.S01E02.mkv",
				Size:    200,
				ModTime: base.Add(time.Minute),
				Season:  1,
				Episode: 2,
			},
		},
	}
}

func cloneScanUnit(unit ScanUnit) ScanUnit {
	unit.Episodes = append([]Episode(nil), unit.Episodes...)
	return unit
}

func TestDigestContract_Identity(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("digest.1 an episode mtime, size or ID change changes the digest", func(t *testing.T) {
				base := sampleScanUnit()
				p := DefaultParams()
				digests := []string{impl.digest(base, p, 1)}

				mtimeChanged := cloneScanUnit(base)
				mtimeChanged.Episodes[0].ModTime = mtimeChanged.Episodes[0].ModTime.Add(time.Second)
				digests = append(digests, impl.digest(mtimeChanged, p, 1))

				sizeChanged := cloneScanUnit(base)
				sizeChanged.Episodes[0].Size++
				digests = append(digests, impl.digest(sizeChanged, p, 1))

				idChanged := cloneScanUnit(base)
				idChanged.Episodes[0].ID = "ep1-renamed"
				digests = append(digests, impl.digest(idChanged, p, 1))

				assertPairwiseDifferent(t, digests)
			})

			t.Run("digest.1 a show key or season change changes the digest", func(t *testing.T) {
				base := sampleScanUnit()
				p := DefaultParams()
				keyChanged := cloneScanUnit(base)
				keyChanged.ShowKey = "stargate atlantis"
				seasonChanged := cloneScanUnit(base)
				seasonChanged.Season = 2
				assertPairwiseDifferent(t, []string{
					impl.digest(base, p, 1),
					impl.digest(keyChanged, p, 1),
					impl.digest(seasonChanged, p, 1),
				})
			})
		})
	}
}

func TestDigestContract_Params(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("digest.1 every Params field participates in the digest", func(t *testing.T) {
				unit := sampleScanUnit()
				base := DefaultParams()
				baseDigest := impl.digest(unit, base, 1)
				paths := paramLeafPaths(reflect.TypeOf(base), nil)
				if len(paths) == 0 {
					t.Fatal("no Params fields discovered")
				}
				for _, path := range paths {
					name := fieldPathName(reflect.TypeOf(base), path)
					t.Run(name, func(t *testing.T) {
						mutated := mutateParams(base, path)
						if mutated == base {
							t.Fatalf("mutation of %s left Params unchanged", name)
						}
						if got := impl.digest(unit, mutated, 1); got == baseDigest {
							t.Fatalf("digest did not change when %s changed", name)
						}
					})
				}
			})
		})
	}
}

func TestDigestContract_ScanMode(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("digest.1 digest.2 the window changes the digest and Digest is stable across calls", func(t *testing.T) {
				unit := sampleScanUnit()
				headTail := DefaultParams()
				full := headTail
				full.Window = Window{}
				if headTail.ScanMode() != "headtail" || full.ScanMode() != "full" {
					t.Fatalf("expected scan modes headtail and full, got %q and %q", headTail.ScanMode(), full.ScanMode())
				}
				headTailDigest := impl.digest(unit, headTail, 1)
				fullDigest := impl.digest(unit, full, 1)
				if headTailDigest == fullDigest {
					t.Fatal("expected different digests for headtail and full windows")
				}
				if again := impl.digest(unit, headTail, 1); again != headTailDigest {
					t.Fatalf("expected Digest to be stable across calls: %q vs %q", headTailDigest, again)
				}
			})
		})
	}
}

func TestDigestContract_Order(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("digest.2 the digest does not depend on the order of unit.Episodes", func(t *testing.T) {
				unit := sampleScanUnit()
				reversed := cloneScanUnit(unit)
				reversed.Episodes[0], reversed.Episodes[1] = reversed.Episodes[1], reversed.Episodes[0]
				p := DefaultParams()
				if got, want := impl.digest(reversed, p, 1), impl.digest(unit, p, 1); got != want {
					t.Fatalf("expected one digest for both orders, got %q and %q", got, want)
				}
			})
		})
	}
}

func TestDigestContract_SkipperVersion(t *testing.T) {
	t.Parallel()
	for _, impl := range contractImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("digest.1 the skipper version participates in the digest", func(t *testing.T) {
				unit := sampleScanUnit()
				p := DefaultParams()
				if impl.digest(unit, p, 1) == impl.digest(unit, p, 2) {
					t.Fatal("expected different digests for skipper versions 1 and 2")
				}
			})
		})
	}
}

func TestDefaultParams(t *testing.T) {
	t.Parallel()
	t.Run("defaultparams.1 equals the README series parameter defaults", func(t *testing.T) {
		want := Params{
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
		if got := DefaultParams(); got != want {
			t.Fatalf("DefaultParams() = %+v, want %+v", got, want)
		}
	})
}

func TestParams_ScanMode(t *testing.T) {
	t.Parallel()
	t.Run("params.scanmode.1 a zero window is full and any other window is headtail", func(t *testing.T) {
		tests := []struct {
			name string
			win  Window
			want string
		}{
			{name: "zero window", win: Window{}, want: "full"},
			{name: "head and tail", win: Window{HeadSec: 480, TailSec: 240}, want: "headtail"},
			{name: "head only", win: Window{HeadSec: 480}, want: "headtail"},
			{name: "tail only", win: Window{TailSec: 240}, want: "headtail"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				p := DefaultParams()
				p.Window = tt.win
				if got := p.ScanMode(); got != tt.want {
					t.Fatalf("ScanMode() = %q, want %q", got, tt.want)
				}
			})
		}
	})
}

func seasonNumbers(show model.ShowSeries) []int {
	out := make([]int, 0, len(show.Seasons))
	for _, season := range show.Seasons {
		out = append(out, season.Season)
	}
	return out
}

func episodeNumbers(season model.ShowSeason) []int {
	out := make([]int, 0, len(season.Episodes))
	for _, ep := range season.Episodes {
		out = append(out, ep.Episode)
	}
	return out
}

func unitEpisodeNumbers(unit ScanUnit) []int {
	out := make([]int, 0, len(unit.Episodes))
	for _, ep := range unit.Episodes {
		out = append(out, ep.Episode)
	}
	return out
}

func assertPairwiseDifferent(t *testing.T, digests []string) {
	t.Helper()
	for i := range digests {
		for j := i + 1; j < len(digests); j++ {
			if digests[i] == digests[j] {
				t.Fatalf("digests %d and %d are equal: %q", i, j, digests[i])
			}
		}
	}
}

func paramLeafPaths(t reflect.Type, prefix []int) [][]int {
	var paths [][]int
	for i := 0; i < t.NumField(); i++ {
		path := append(append([]int(nil), prefix...), i)
		field := t.Field(i)
		if field.Type.Kind() == reflect.Struct {
			paths = append(paths, paramLeafPaths(field.Type, path)...)
			continue
		}
		paths = append(paths, path)
	}
	return paths
}

func fieldPathName(t reflect.Type, path []int) string {
	name := ""
	for _, i := range path {
		field := t.Field(i)
		name = field.Name
		t = field.Type
	}
	return name
}

func mutateParams(base Params, path []int) Params {
	value := reflect.New(reflect.TypeOf(base)).Elem()
	value.Set(reflect.ValueOf(base))
	target := value
	for _, i := range path {
		target = target.Field(i)
	}
	switch target.Kind() {
	case reflect.Int:
		target.SetInt(target.Int() + 1)
	case reflect.Float64:
		target.SetFloat(target.Float() + 0.01)
	default:
		panic("unsupported Params field kind: " + target.Kind().String())
	}
	return value.Interface().(Params)
}
