package storage

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"

	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
)

// skippableWriterImpl is one implementation of the SkippableWriter contract.
// Every contract test runs against each implementation, including fakes.
type skippableWriterImpl struct {
	name string
	new  func(t *testing.T, storeDir string) *store
}

func skippableWriterImplementations() []skippableWriterImpl {
	return []skippableWriterImpl{
		{name: "store", new: openSkippableStore},
	}
}

// openSkippableStore opens a store over storeDir, loading whatever is already
// persisted there.
func openSkippableStore(t *testing.T, storeDir string) *store {
	t.Helper()
	s := NewStore(
		WithStorePath(storeDir),
		WithTranscodeCacheDir(t.TempDir()),
	)
	s.classifier = &mockClassifier{SetupFunc: func(context.Context) error { return nil }}
	if _, err := s.Setup(context.Background()); err != nil {
		t.Fatalf("Setup over %q: %v", storeDir, err)
	}
	return s
}

// skippableEpisode writes one episode's media file and returns the item the
// store identifies it by; the ID is the one a bare re-store resolves to.
func skippableEpisode(t *testing.T, mediaDir, name string) model.Item {
	t.Helper()
	mediaPath := path.Join(mediaDir, name)
	if err := os.WriteFile(mediaPath, []byte("episode bytes for "+name), 0o644); err != nil {
		t.Fatalf("write episode media file: %v", err)
	}
	meta := json.RawMessage(`{"showName":"Skippable Show","season":1}`)
	return model.Item{
		ID:       generateID(mediaPath),
		Name:     name,
		Path:     mediaPath,
		MIMEType: "video/x-matroska",
		Metadata: &meta,
	}
}

// seedSkippableUnit stores one episode per name and returns the stored items.
func seedSkippableUnit(t *testing.T, s *store, mediaDir string, names ...string) []model.Item {
	t.Helper()
	items := make([]model.Item, len(names))
	for i, name := range names {
		items[i] = skippableEpisode(t, mediaDir, name)
		if err := s.Store(context.Background(), items[i]); err != nil {
			t.Fatalf("Store %q: %v", name, err)
		}
	}
	return items
}

// skippableState is everything a set call may touch: the segments of every
// cached item and the content of every store directory entry.
type skippableState struct {
	segments map[string][]model.SkippableSegment
	files    map[string]string
}

func captureSkippableState(t *testing.T, s *store, storeDir string) skippableState {
	t.Helper()
	segments := make(map[string][]model.SkippableSegment)
	for _, item := range s.Snapshot() {
		segments[item.ID] = item.Skippable
	}
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatalf("ReadDir store dir: %v", err)
	}
	files := make(map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			files[entry.Name()] = "<dir>"
			continue
		}
		raw, err := os.ReadFile(path.Join(storeDir, entry.Name()))
		if err != nil {
			t.Fatalf("read store file %q: %v", entry.Name(), err)
		}
		files[entry.Name()] = string(raw)
	}
	return skippableState{segments: segments, files: files}
}

// mustBeUnchanged fails when the cache or any store file differs from before.
func mustBeUnchanged(t *testing.T, s *store, storeDir string, before skippableState) {
	t.Helper()
	after := captureSkippableState(t, s, storeDir)
	if !reflect.DeepEqual(before.segments, after.segments) {
		t.Fatalf("the cached segments changed:\nbefore %+v\nafter  %+v", before.segments, after.segments)
	}
	if !reflect.DeepEqual(before.files, after.files) {
		t.Fatalf("the store files changed:\nbefore %+v\nafter  %+v", before.files, after.files)
	}
}

func storedSkippable(t *testing.T, s *store, id string) []model.SkippableSegment {
	t.Helper()
	item, err := s.GetItemByID(id)
	if err != nil {
		t.Fatalf("GetItemByID(%q): %v", id, err)
	}
	return item.Skippable
}

func diskSkippable(t *testing.T, storeDir, id string) []model.SkippableSegment {
	t.Helper()
	raw, err := os.ReadFile(path.Join(storeDir, id))
	if err != nil {
		t.Fatalf("read store file for %q: %v", id, err)
	}
	var item model.Item
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("decode store file for %q: %v", id, err)
	}
	return item.Skippable
}

func seg(startSec, endSec float64, kind model.SkippableKind) model.SkippableSegment {
	return model.SkippableSegment{StartSec: startSec, EndSec: endSec, Kind: kind}
}

func mustSegments(t *testing.T, got []model.SkippableSegment, want ...model.SkippableSegment) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("segments = %+v, want %+v", got, want)
	}
}

func unitIDs(items []model.Item) []string {
	ids := make([]string, len(items))
	for i, item := range items {
		ids[i] = item.ID
	}
	return ids
}

// TestSkippableWriterContract_Replace proves acceptance row 1.
func TestSkippableWriterContract_Replace(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.1 skippablewriter.setskippable.4 E2 a valid write sets the listed episodes and clears the rest of the unit", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
				outside := seedSkippableUnit(t, s, mediaDir, "other.mkv")[0]
				if err := w.SetSkippable([]string{outside.ID}, map[string][]model.SkippableSegment{
					outside.ID: {seg(0, 5, model.SkippableOther)},
				}); err != nil {
					t.Fatalf("annotate the item outside the unit: %v", err)
				}

				wantA := []model.SkippableSegment{
					seg(0, 45, model.SkippableRecap),
					seg(300, 360, model.SkippableCredits),
				}
				wantB := []model.SkippableSegment{seg(10, 40, model.SkippableIntro)}
				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: wantA,
					unit[1].ID: wantB,
				}); err != nil {
					t.Fatalf("SetSkippable: %v", err)
				}

				mustSegments(t, storedSkippable(t, s, unit[0].ID), wantA...)
				mustSegments(t, storedSkippable(t, s, unit[1].ID), wantB...)
				mustSegments(t, storedSkippable(t, s, unit[2].ID))
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), wantA...)
				mustSegments(t, diskSkippable(t, storeDir, unit[1].ID), wantB...)
				mustSegments(t, diskSkippable(t, storeDir, unit[2].ID))

				mustSegments(t, storedSkippable(t, s, outside.ID), seg(0, 5, model.SkippableOther))
				mustSegments(t, diskSkippable(t, storeDir, outside.ID), seg(0, 5, model.SkippableOther))
			})
		})
	}
}

// TestSkippableWriterContract_Clear proves acceptance row 1 for the clearing
// half of a unit write.
func TestSkippableWriterContract_Clear(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.1 an empty entries map clears every episode of the unit", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
				annotated := map[string][]model.SkippableSegment{}
				for i, item := range unit {
					annotated[item.ID] = []model.SkippableSegment{
						seg(float64(i), float64(10+i), model.SkippableIntro),
					}
				}
				if err := w.SetSkippable(unitIDs(unit), annotated); err != nil {
					t.Fatalf("annotate the unit: %v", err)
				}

				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{}); err != nil {
					t.Fatalf("clear the unit: %v", err)
				}
				for _, item := range unit {
					mustSegments(t, storedSkippable(t, s, item.ID))
					mustSegments(t, diskSkippable(t, storeDir, item.ID))
					raw, err := os.ReadFile(path.Join(storeDir, item.ID))
					if err != nil {
						t.Fatalf("read store file for %q: %v", item.ID, err)
					}
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(raw, &fields); err != nil {
						t.Fatalf("decode store file for %q: %v", item.ID, err)
					}
					if segments, ok := fields["skippable"]; ok {
						t.Fatalf("store file for %q still carries segments: %s", item.ID, segments)
					}
				}
			})
		})
	}
}

// TestSkippableWriterContract_Validation proves acceptance rows 2, 3 and 4.
func TestSkippableWriterContract_Validation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		segments  []model.SkippableSegment
		kindInErr string
	}{
		{name: "end equal to start", segments: []model.SkippableSegment{seg(10, 10, model.SkippableIntro)}},
		{name: "end before start", segments: []model.SkippableSegment{seg(20, 10, model.SkippableIntro)}},
		{name: "negative start", segments: []model.SkippableSegment{seg(-0.5, 10, model.SkippableIntro)}},
		{name: "NaN start", segments: []model.SkippableSegment{seg(math.NaN(), 10, model.SkippableIntro)}},
		{name: "Inf end", segments: []model.SkippableSegment{seg(0, math.Inf(1), model.SkippableIntro)}},
		{name: "unknown kind ad", segments: []model.SkippableSegment{seg(0, 10, "ad")}, kindInErr: "ad"},
		{name: "unsorted pair", segments: []model.SkippableSegment{
			seg(10, 20, model.SkippableRecap),
			seg(5, 8, model.SkippableIntro),
		}},
		{name: "overlapping pair", segments: []model.SkippableSegment{
			seg(10, 20, model.SkippableRecap),
			seg(15, 25, model.SkippableIntro),
		}},
		{name: "empty segment", segments: []model.SkippableSegment{seg(7, 7, model.SkippableCredits)}},
	}
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run("skippablewriter.setskippable.2 skippablewriter.setskippable.3 K1 K5 "+tc.name+" is refused and nothing changes", func(t *testing.T) {
					storeDir, mediaDir := t.TempDir(), t.TempDir()
					s := impl.new(t, storeDir)
					var w agents.SkippableWriter = s
					unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
					previous := map[string][]model.SkippableSegment{
						unit[0].ID: {seg(1, 2, model.SkippableRecap)},
						unit[1].ID: {seg(3, 4, model.SkippableIntro)},
						unit[2].ID: {seg(5, 6, model.SkippableCredits)},
					}
					if err := w.SetSkippable(unitIDs(unit), previous); err != nil {
						t.Fatalf("annotate the unit: %v", err)
					}
					before := captureSkippableState(t, s, storeDir)

					err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
						unit[0].ID: tc.segments,
						unit[1].ID: {seg(100, 200, model.SkippablePreview)},
					})
					if err == nil {
						t.Fatalf("expected %q to be refused, the write was accepted", tc.name)
					}
					for _, wantInErr := range []string{unit[0].ID, "segment", tc.kindInErr} {
						if wantInErr == "" {
							continue
						}
						if !strings.Contains(err.Error(), wantInErr) {
							t.Fatalf("error %q does not name %q", err, wantInErr)
						}
					}
					mustBeUnchanged(t, s, storeDir, before)
				})
			}
		})
	}
}

// TestSkippableWriterContract_Adjacent proves acceptance row 3 for the allowed
// zero-length gap.
func TestSkippableWriterContract_Adjacent(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.2 K1 adjacent segments are accepted and stored in order", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv")
				want := []model.SkippableSegment{
					seg(10, 20, model.SkippableRecap),
					seg(20, 30, model.SkippableIntro),
				}
				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: want,
				}); err != nil {
					t.Fatalf("SetSkippable with adjacent segments: %v", err)
				}
				mustSegments(t, storedSkippable(t, s, unit[0].ID), want...)
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), want...)
			})
		})
	}
}

// TestSkippableWriterContract_Refusals proves acceptance row 5.
func TestSkippableWriterContract_Refusals(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.6 an unknown item ID in ids is refused", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv")
				before := captureSkippableState(t, s, storeDir)

				ghost := "ghost-id"
				err := w.SetSkippable([]string{unit[0].ID, ghost}, map[string][]model.SkippableSegment{
					unit[0].ID: {seg(0, 10, model.SkippableIntro)},
				})
				if err == nil {
					t.Fatal("expected an unknown item ID to be refused")
				}
				if !strings.Contains(err.Error(), ghost) {
					t.Fatalf("error %q does not name %q", err, ghost)
				}
				mustBeUnchanged(t, s, storeDir, before)
				for _, item := range s.Snapshot() {
					if item.ID == ghost {
						t.Fatal("the unknown item was inserted into the store")
					}
				}
			})

			t.Run("skippablewriter.setskippable.1 K3 an entry for an item outside ids is refused", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv")
				before := captureSkippableState(t, s, storeDir)

				err := w.SetSkippable([]string{unit[0].ID}, map[string][]model.SkippableSegment{
					unit[0].ID: {seg(0, 10, model.SkippableIntro)},
					unit[1].ID: {seg(0, 5, model.SkippableRecap)},
				})
				if err == nil {
					t.Fatal("expected an entry outside the scan unit to be refused")
				}
				if !strings.Contains(err.Error(), unit[1].ID) {
					t.Fatalf("error %q does not name %q", err, unit[1].ID)
				}
				mustBeUnchanged(t, s, storeDir, before)
			})
		})
	}
}

// TestSkippableWriterContract_AllOrNothing proves acceptance row 8.
func TestSkippableWriterContract_AllOrNothing(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.3 K3 one invalid episode leaves the other episodes of the call unchanged", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
				previous := map[string][]model.SkippableSegment{
					unit[0].ID: {seg(1, 2, model.SkippableRecap)},
					unit[1].ID: {seg(3, 4, model.SkippableIntro)},
					unit[2].ID: {seg(5, 6, model.SkippableCredits)},
				}
				if err := w.SetSkippable(unitIDs(unit), previous); err != nil {
					t.Fatalf("annotate the unit: %v", err)
				}
				before := captureSkippableState(t, s, storeDir)

				err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: {seg(10, 20, model.SkippableRecap)},
					unit[1].ID: {seg(10, 20, model.SkippableIntro), seg(15, 25, model.SkippableCredits)},
					unit[2].ID: {seg(30, 40, model.SkippablePreview)},
				})
				if err == nil {
					t.Fatal("expected the invalid second episode to refuse the whole call")
				}
				if !strings.Contains(err.Error(), unit[1].ID) {
					t.Fatalf("error %q does not name %q", err, unit[1].ID)
				}
				mustBeUnchanged(t, s, storeDir, before)
			})
		})
	}
}

// TestSkippableWriterContract_PreserveOnStore proves acceptance row 6.
func TestSkippableWriterContract_PreserveOnStore(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.5 R4 K3 a re-store without an ID and again with its ID keeps the stored segments", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv")
				want := []model.SkippableSegment{
					seg(0, 45, model.SkippableRecap),
					seg(300, 360, model.SkippableCredits),
				}
				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: want,
				}); err != nil {
					t.Fatalf("annotate the unit: %v", err)
				}

				bare := model.Item{
					Name:     unit[0].Name,
					Path:     unit[0].Path,
					MIMEType: "video/x-matroska",
				}
				if err := s.Store(context.Background(), bare); err != nil {
					t.Fatalf("bare re-store: %v", err)
				}
				mustSegments(t, storedSkippable(t, s, unit[0].ID), want...)
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), want...)

				withID := unit[0]
				withID.Size = 4242
				if err := s.Store(context.Background(), withID); err != nil {
					t.Fatalf("re-store with its ID: %v", err)
				}
				mustSegments(t, storedSkippable(t, s, unit[0].ID), want...)
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), want...)

				if got := len(s.Snapshot()); got != len(unit) {
					t.Fatalf("the re-stores changed the item count to %d, want %d", got, len(unit))
				}
				mustSegments(t, storedSkippable(t, s, unit[1].ID))
			})

			t.Run("skippablewriter.setskippable.5 K3 a metadata update and a re-store of an item captured before the write keep the segments", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv")
				stale, err := s.GetItemByID(unit[0].ID)
				if err != nil {
					t.Fatalf("GetItemByID before the write: %v", err)
				}
				want := []model.SkippableSegment{
					seg(0, 45, model.SkippableRecap),
					seg(300, 360, model.SkippableCredits),
				}
				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: want,
				}); err != nil {
					t.Fatalf("annotate the unit: %v", err)
				}
				if stale.Skippable != nil {
					t.Fatalf("the pre-write item already carries segments: %+v", stale.Skippable)
				}

				if err := s.UpdateMetadata(stale, `{"genre":"scifi"}`); err != nil {
					t.Fatalf("UpdateMetadata with the pre-write item: %v", err)
				}
				updated, err := s.GetItemByID(unit[0].ID)
				if err != nil {
					t.Fatalf("GetItemByID after the metadata update: %v", err)
				}
				if updated.Metadata == nil || !strings.Contains(string(*updated.Metadata), `"genre":"scifi"`) {
					t.Fatalf("the metadata update did not land: %v", updated.Metadata)
				}
				mustSegments(t, updated.Skippable, want...)
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), want...)

				if err := s.store(stale); err != nil {
					t.Fatalf("re-store the pre-write item: %v", err)
				}
				mustSegments(t, storedSkippable(t, s, unit[0].ID), want...)
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), want...)
				mustSegments(t, storedSkippable(t, s, unit[1].ID))
			})
		})
	}
}

// TestSkippableWriterContract_SurvivesRestart proves acceptance row 7.
func TestSkippableWriterContract_SurvivesRestart(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.5 R4 a fresh store over the same directory carries the same segments", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
				wantA := []model.SkippableSegment{seg(0, 45, model.SkippableRecap)}
				wantB := []model.SkippableSegment{seg(10, 40, model.SkippableIntro), seg(40, 50, model.SkippableBumper)}
				if err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: wantA,
					unit[1].ID: wantB,
				}); err != nil {
					t.Fatalf("SetSkippable: %v", err)
				}

				restarted := impl.new(t, storeDir)
				mustSegments(t, storedSkippable(t, restarted, unit[0].ID), wantA...)
				mustSegments(t, storedSkippable(t, restarted, unit[1].ID), wantB...)
				mustSegments(t, storedSkippable(t, restarted, unit[2].ID))
				if got := len(restarted.Snapshot()); got != len(unit) {
					t.Fatalf("the restarted store holds %d items, want %d", got, len(unit))
				}
			})
		})
	}
}

// TestSkippableWriterContract_UnwritableStore proves acceptance row 8 for a
// write that fails midway through the unit.
func TestSkippableWriterContract_UnwritableStore(t *testing.T) {
	t.Parallel()
	for _, impl := range skippableWriterImplementations() {
		t.Run(impl.name, func(t *testing.T) {
			t.Run("skippablewriter.setskippable.3 a store file that cannot be written leaves the cache and the other files unchanged", func(t *testing.T) {
				storeDir, mediaDir := t.TempDir(), t.TempDir()
				s := impl.new(t, storeDir)
				var w agents.SkippableWriter = s
				unit := seedSkippableUnit(t, s, mediaDir, "ep1.mkv", "ep2.mkv", "ep3.mkv")
				previous := map[string][]model.SkippableSegment{
					unit[0].ID: {seg(1, 2, model.SkippableRecap)},
					unit[1].ID: {seg(3, 4, model.SkippableIntro)},
					unit[2].ID: {seg(5, 6, model.SkippableCredits)},
				}
				if err := w.SetSkippable(unitIDs(unit), previous); err != nil {
					t.Fatalf("annotate the unit: %v", err)
				}

				blocked := path.Join(storeDir, unit[1].ID)
				if err := os.Remove(blocked); err != nil {
					t.Fatalf("remove the store file: %v", err)
				}
				if err := os.Mkdir(blocked, 0o755); err != nil {
					t.Fatalf("put a directory where the store file was: %v", err)
				}
				before := captureSkippableState(t, s, storeDir)

				err := w.SetSkippable(unitIDs(unit), map[string][]model.SkippableSegment{
					unit[0].ID: {seg(10, 20, model.SkippableRecap)},
					unit[1].ID: {seg(30, 40, model.SkippableIntro)},
					unit[2].ID: {seg(50, 60, model.SkippableCredits)},
				})
				if err == nil {
					t.Fatal("expected the unwritable store file to fail the call")
				}
				if !strings.Contains(err.Error(), unit[1].ID) {
					t.Fatalf("error %q does not name %q", err, unit[1].ID)
				}
				mustBeUnchanged(t, s, storeDir, before)
				mustSegments(t, storedSkippable(t, s, unit[0].ID), seg(1, 2, model.SkippableRecap))
				mustSegments(t, storedSkippable(t, s, unit[1].ID), seg(3, 4, model.SkippableIntro))
				mustSegments(t, storedSkippable(t, s, unit[2].ID), seg(5, 6, model.SkippableCredits))
				mustSegments(t, diskSkippable(t, storeDir, unit[0].ID), seg(1, 2, model.SkippableRecap))
				mustSegments(t, diskSkippable(t, storeDir, unit[2].ID), seg(5, 6, model.SkippableCredits))
			})
		})
	}
}
