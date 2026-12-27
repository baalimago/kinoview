package storage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"slices"

	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/model"
)

var _ agents.SkippableWriter = (*store)(nil)

// SetSkippable replaces the whole skippable annotation set of one scan unit:
// every listed episode is set to the segments entries holds for it (or cleared
// when entries names none), and items outside ids are left alone. Every id and
// every segment is validated before anything is written, and a failed write
// restores the files it already replaced, so a refused or failed call leaves
// the cache and every store file unchanged. (skippablewriter.setskippable.1,
// .2, .3, .4, .6)
func (s *store) SetSkippable(ids []string, entries map[string][]model.SkippableSegment) error {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()

	writes, err := s.planSkippable(ids, entries)
	if err != nil {
		return err
	}
	return s.commitSkippable(writes)
}

// skippableWrite is one item's store file as a set call leaves it.
type skippableWrite struct {
	id   string
	item model.Item
}

// planSkippable validates one scan-unit write and returns the items it would
// store, in ids order. It changes nothing. Caller must hold s.cacheMu.Lock().
func (s *store) planSkippable(ids []string, entries map[string][]model.SkippableSegment) ([]skippableWrite, error) {
	unit := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := s.cache[id]; !ok {
			return nil, fmt.Errorf("skippable: unknown item id %q", id)
		}
		unit[id] = struct{}{}
	}
	outside := make([]string, 0)
	for id := range entries {
		if _, ok := unit[id]; !ok {
			outside = append(outside, id)
		}
	}
	if len(outside) > 0 {
		slices.Sort(outside)
		return nil, fmt.Errorf("skippable: entry %q is not in the scan unit ids", outside[0])
	}

	writes := make([]skippableWrite, 0, len(unit))
	seen := make(map[string]struct{}, len(unit))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		segments := entries[id]
		if err := validateSkippable(id, segments); err != nil {
			return nil, err
		}
		item := s.cache[id]
		item.Skippable = copySkippable(segments)
		writes = append(writes, skippableWrite{id: id, item: item})
	}
	return writes, nil
}

// commitSkippable writes every item of a validated plan and swaps the cache
// over only once every file landed. A failure restores the files already
// replaced, so no half of the unit is persisted. Caller must hold
// s.cacheMu.Lock().
func (s *store) commitSkippable(writes []skippableWrite) error {
	restore := skippableRestore{}
	for _, w := range writes {
		target := path.Join(s.storePath, w.id)
		backup, err := backupSkippableFile(target)
		if err != nil {
			restore.run()
			return err
		}
		raw, err := encodeSkippableItem(w.item)
		if err != nil {
			restore.run()
			return err
		}
		if err := writeSkippableFile(target, raw); err != nil {
			restore.run()
			return fmt.Errorf("skippable: write item %q: %w", w.id, err)
		}
		restore.remember(backup)
	}
	for _, w := range writes {
		s.cache[w.id] = w.item
	}
	return nil
}

// skippableBackup is the on-disk state of one store file before a set call
// replaced it.
type skippableBackup struct {
	path    string
	existed bool
	bytes   []byte
}

// skippableRestore undoes the store files a failed set call already replaced.
type skippableRestore struct {
	backups []skippableBackup
}

func (r *skippableRestore) remember(b skippableBackup) {
	r.backups = append(r.backups, b)
}

// run puts every remembered file back the way it was. It is best effort: the
// call is already failing, so nothing better is left to report it to.
func (r *skippableRestore) run() {
	for _, b := range r.backups {
		if !b.existed {
			_ = os.Remove(b.path)
			continue
		}
		_ = writeSkippableFile(b.path, b.bytes)
	}
}

// validateSkippable checks one episode's segment list: finite bounds,
// 0 <= start < end, a closed-set kind, sorted and non-overlapping with
// adjacent segments allowed. (skippablewriter.setskippable.2, K1, K5)
func validateSkippable(itemID string, segments []model.SkippableSegment) error {
	for i, seg := range segments {
		if err := validateSkippableSegment(itemID, i, seg); err != nil {
			return err
		}
		if i == 0 {
			continue
		}
		prev := segments[i-1]
		if seg.StartSec < prev.StartSec {
			return fmt.Errorf(
				"skippable: item %q segment %d: start %v is before the previous start %v, the list must be sorted",
				itemID, i, seg.StartSec, prev.StartSec,
			)
		}
		if seg.StartSec < prev.EndSec {
			return fmt.Errorf(
				"skippable: item %q segment %d: start %v overlaps the previous segment ending at %v",
				itemID, i, seg.StartSec, prev.EndSec,
			)
		}
	}
	return nil
}

// validateSkippableSegment checks one segment on its own.
func validateSkippableSegment(itemID string, index int, seg model.SkippableSegment) error {
	if isNonFinite(seg.StartSec) || isNonFinite(seg.EndSec) {
		return fmt.Errorf(
			"skippable: item %q segment %d: bounds must be finite, got [%v, %v)",
			itemID, index, seg.StartSec, seg.EndSec,
		)
	}
	if seg.StartSec < 0 {
		return fmt.Errorf(
			"skippable: item %q segment %d: start %v is negative",
			itemID, index, seg.StartSec,
		)
	}
	if seg.EndSec <= seg.StartSec {
		return fmt.Errorf(
			"skippable: item %q segment %d: end %v is not after start %v",
			itemID, index, seg.EndSec, seg.StartSec,
		)
	}
	if !isSkippableKind(seg.Kind) {
		return fmt.Errorf(
			"skippable: item %q segment %d: unknown kind %q",
			itemID, index, seg.Kind,
		)
	}
	return nil
}

func isNonFinite(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0)
}

func isSkippableKind(kind model.SkippableKind) bool {
	switch kind {
	case model.SkippableRecap,
		model.SkippableIntro,
		model.SkippableCredits,
		model.SkippablePreview,
		model.SkippableBumper,
		model.SkippableOther:
		return true
	}
	return false
}

// copySkippable hands back an owned copy of segments; an empty list becomes
// nil so the item's JSON omits the field.
func copySkippable(segments []model.SkippableSegment) []model.SkippableSegment {
	if len(segments) == 0 {
		return nil
	}
	return append([]model.SkippableSegment(nil), segments...)
}

// backupSkippableFile reads the current bytes of one store file so a failing
// set call can put them back.
func backupSkippableFile(target string) (skippableBackup, error) {
	raw, err := os.ReadFile(target)
	if os.IsNotExist(err) {
		return skippableBackup{path: target}, nil
	}
	if err != nil {
		return skippableBackup{}, fmt.Errorf("skippable: back up store file %q: %w", target, err)
	}
	return skippableBackup{path: target, existed: true, bytes: raw}, nil
}

// encodeSkippableItem encodes one item exactly the way persistToDisk does.
func encodeSkippableItem(item model.Item) ([]byte, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(item); err != nil {
		return nil, fmt.Errorf("skippable: encode item %q: %w", item.ID, err)
	}
	return buf.Bytes(), nil
}

// writeSkippableFile replaces target with raw in one rename, so a store file
// is never half written.
func writeSkippableFile(target string, raw []byte) error {
	dir, name := path.Split(target)
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp store file: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return fmt.Errorf("write temp store file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp store file: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename temp store file: %w", err)
	}
	return nil
}
