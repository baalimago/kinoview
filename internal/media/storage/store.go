package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baalimago/clai/pkg/text/models"
	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/go_away_boilerplate/pkg/debug"
	"github.com/baalimago/go_away_boilerplate/pkg/misc"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/agents/classifier"
	"github.com/baalimago/kinoview/internal/model"
)

type store struct {
	storePath         string
	cacheMu           *sync.RWMutex
	cache             map[string]model.Item
	subtitleManager   agents.StreamManager
	transcodeCacheDir string
	transcodeMu       sync.Mutex

	classifier               agents.Classifier
	classifierMu             sync.RWMutex
	classificationLogsOutdir string
	classificationWorkers    int
	classifierErrors         chan error
	classificationRequest    chan classificationCandidate
	// started reports whether Start has spawned the classification station. The
	// queue is unbuffered, so enqueuing without a consumer deadlocks the caller.
	started atomic.Bool

	classificationRate             float64
	classificationBurst            int
	classificationStartupCooldown  time.Duration
	classificationStationStartTime time.Time
	rateLimiter                    *rateLimiter
	memoryThreshold                float64
	classificationMaxAttempts      int
	classificationTimeout          time.Duration

	// totalMemory returns the machine's total RAM in bytes. Defaults to
	// totalSystemMemory; tests override it per store so the memory guard is
	// deterministic without mutating package-global state.
	totalMemory func() uint64

	inFlight sync.Map

	startupWriteWindow      time.Duration
	startupWriteWindowStart atomic.Int64
	dirtyMu                 sync.Mutex
	dirty                   map[string]struct{}

	// pendingRequeue holds externally reset items waiting to be re-enqueued
	// by the requeue loop (see store_dir_watch.go).
	pendingRequeueMu sync.Mutex
	pendingRequeue   map[string]struct{}

	readyChan chan struct{}

	// wg tracks every background goroutine Start spawns so Wait can block
	// until they have all exited.
	wg sync.WaitGroup

	debug bool
}

type StoreOption func(*store)

func WithSubtitlesManager(subsM agents.StreamManager) StoreOption {
	return func(s *store) {
		s.subtitleManager = subsM
	}
}

func WithClassifier(classifier agents.Classifier) StoreOption {
	return func(s *store) {
		s.classifier = classifier
	}
}

// SetClassifier allows updating the classifier after store creation.
func (s *store) SetClassifier(c agents.Classifier) {
	s.classifierMu.Lock()
	s.classifier = c
	s.classifierMu.Unlock()
}

func WithStorePath(storePath string) StoreOption {
	return func(s *store) {
		s.storePath = storePath
	}
}

func WithClassificationWorkers(amWorkers int) StoreOption {
	return func(s *store) {
		s.classificationWorkers = amWorkers
	}
}

func WithClassificationRate(ratePerSec float64) StoreOption {
	return func(s *store) {
		s.classificationRate = ratePerSec
	}
}

func WithClassificationBurst(burst int) StoreOption {
	return func(s *store) {
		s.classificationBurst = burst
	}
}

func WithClassificationStartupCooldown(d time.Duration) StoreOption {
	return func(s *store) {
		s.classificationStartupCooldown = d
	}
}

// WithMemoryThreshold sets the fraction of runtime.MemStats.Sys above which
// new classifications are dropped. Default 0.8 (80%). Values <= 0 or >= 1 disable the check.
func WithMemoryThreshold(threshold float64) StoreOption {
	return func(s *store) {
		s.memoryThreshold = threshold
	}
}

// WithClassificationMaxAttempts sets the maximum number of classification attempts
// before an item is permanently skipped. Default 5.
func WithClassificationMaxAttempts(n int) StoreOption {
	return func(s *store) {
		s.classificationMaxAttempts = n
	}
}

// WithClassificationTimeout sets the wall-clock cap for one Classify call. A
// classifier stuck on a looping model (endless reasoning stream, the
// 2026-08-11 OOM root cause) is aborted after this duration and the attempt
// counts against the item's max-attempts budget. Zero disables the cap.
func WithClassificationTimeout(d time.Duration) StoreOption {
	return func(s *store) {
		s.classificationTimeout = d
	}
}

// WithStartupWriteDelay sets the duration after Start() during which store writes
// are deferred and batched. After the delay expires (or ctx cancels), all dirty
// items are flushed to disk in a single batch. Default 30s. Zero or negative
// disables batching (immediate writes).
func WithStartupWriteDelay(d time.Duration) StoreOption {
	return func(s *store) {
		s.startupWriteWindow = d
	}
}

func NewStore(opts ...StoreOption) *store {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		ancli.Warnf("failed to find user config dir: %v", err)
	}
	kinoviewCfgPath := path.Join(cfgDir, "kinoview")
	storePath := path.Join(kinoviewCfgPath, "store")
	classifierLogOut := path.Join(kinoviewCfgPath, "classifierLogs")
	err = os.MkdirAll(classifierLogOut, 0o755)
	if err != nil {
		ancli.Errf("failed to create classifier logs dir: %v", err)
	}

	s := &store{
		debug:     misc.Truthy(os.Getenv("DEBUG")),
		storePath: storePath,
		cache:     make(map[string]model.Item),
		cacheMu:   &sync.RWMutex{},
		classifier: classifier.New(models.Configurations{
			Model:     "gpt-5",
			ConfigDir: kinoviewCfgPath,
			InternalTools: []models.ToolName{
				models.CatTool,
				models.FindTool,
				models.FFProbeTool,
				models.WebsiteTextTool,
				models.RipGrepTool,
			},
		}),
		classificationRequest:         make(chan classificationCandidate),
		classifierErrors:              make(chan error),
		classificationWorkers:         2,
		classificationRate:            0.2,
		classificationBurst:           3,
		classificationStartupCooldown: 10 * time.Second,
		classificationLogsOutdir:      classifierLogOut,
		memoryThreshold:               0.8,
		classificationMaxAttempts:     5,
		classificationTimeout:         5 * time.Minute,
		startupWriteWindow:            30 * time.Second,
		dirty:                         make(map[string]struct{}),
		pendingRequeue:                make(map[string]struct{}),
		totalMemory:                   totalSystemMemory,

		// Buffered chanel to not cause regression since it's currently only used in classify
		// Large enough buffre to ever cause congestion due to waiting for it to be ready
		readyChan: make(chan struct{}, 10000),
	}

	for _, opt := range opts {
		opt(s)
	}
	if s.transcodeCacheDir == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil {
			s.transcodeCacheDir = path.Join(cacheDir, "kinoview", "transcodes")
		}
	}

	return s
}

func (s *store) Ready() <-chan struct{} {
	return s.readyChan
}

// loadPersistedItems loads persisted items whose underlying paths still exist.
//
//	(store.loadpersisteditems.1) Every loaded item carries Size and ModTime from
//	the os.Stat result for its underlying path, replacing persisted values. (S8)
func (s *store) loadPersistedItems(storeDirPath string) error {
	files, err := os.ReadDir(storeDirPath)
	if err != nil {
		return fmt.Errorf("failed to list directory: '%v', err: %w", storeDirPath, err)
	}

	// Build up a new cache and swap it in one shot to minimize lock contention.
	// This avoids taking the cache lock once per file.
	newCache := make(map[string]model.Item, len(files))

	tot := len(files)
	increments := max(tot/10, 1)
	ancli.Noticef("found: %v media items to load", tot)
	t0 := time.Now()
	for i, file := range files {
		if i%increments == 0 {
			elapsed := time.Since(t0)
			if i > 0 {
				avgPerItem := elapsed / time.Duration(i)
				remaining := time.Duration(tot-i) * avgPerItem
				ancli.Noticef("(%v/%v), estimated done in: %v", i, tot, remaining)
			} else {
				ancli.Noticef("(%v/%v), estimated done in: %v", i, tot, time.Duration(0))
			}
		}
		if file.IsDir() {
			continue
		}
		filePath := path.Join(storeDirPath, file.Name())

		f, err := os.Open(filePath)
		if err != nil {
			ancli.Warnf("failed to open file: '%v', err: %v", filePath, err)
			continue
		}

		var item model.Item
		decErr := json.NewDecoder(f).Decode(&item)
		closeErr := f.Close()
		if decErr != nil {
			ancli.Warnf("failed to decode items in file: '%v', err: %v", filePath, decErr)
			continue
		}
		if closeErr != nil {
			ancli.Warnf("failed to close file: '%v', err: %v", filePath, closeErr)
		}

		underlyingFilePath := item.Path
		info, err := os.Stat(underlyingFilePath)
		if err != nil {
			if os.IsNotExist(err) {
				ancli.Warnf("couldnt find underlying file: '%v', removing index: '%v'", underlyingFilePath, filePath)
				// Best-effort cleanup.
				if remErr := os.Remove(filePath); remErr != nil && !os.IsNotExist(remErr) {
					ancli.Warnf("failed to remove stale index: '%v', err: %v", filePath, remErr)
				}
				continue
			}
			ancli.Warnf("failed to stat underlying file: '%v' (index: '%v'), err: %v", underlyingFilePath, filePath, err)
			continue
		}
		item.Size = info.Size()
		item.ModTime = info.ModTime()

		if item.ID == "" {
			ancli.Warnf("skipping item with empty ID from file: '%v'", filePath)
			continue
		}
		newCache[item.ID] = item
	}

	s.cacheMu.Lock()
	maps.Copy(s.cache, newCache)
	s.cacheMu.Unlock()
	return nil
}

// Setup the jsonStore by loading all files from storeDirPath and adding all
// items found to cache
func (s *store) Setup(ctx context.Context) (<-chan error, error) {
	ancli.Noticef("setting up json store")

	if _, err := os.Stat(s.storePath); err != nil {
		os.MkdirAll(s.storePath, 0o755)
	}
	err := s.loadPersistedItems(s.storePath)
	if err != nil {
		return nil, fmt.Errorf("jsonStore Setup failed to load persisted items: %w", err)
	}

	s.classifierMu.RLock()
	cl := s.classifier
	s.classifierMu.RUnlock()
	if cl != nil {
		ancli.Noticef("setting up classifier")
		err = cl.Setup(ctx)
		if err != nil {
			ancli.Errf("failed to setup classifier, classifications wont be possible. Err: %v", err)
		}
	}

	s.classifierErrors = make(chan error)
	s.readyChan <- struct{}{}
	return s.classifierErrors, nil
}

func (s *store) Start(ctx context.Context) {
	// Initialize rate limiter and cooldown timer before spawning the goroutine
	// to avoid data races with AddToClassificationQueue.
	s.classificationStationStartTime = time.Now()
	// Also set here, eagerly: the station runs in a goroutine below, and an
	// enqueue arriving before it schedules would otherwise be dropped.
	s.started.Store(true)
	s.rateLimiter = newRateLimiter(s.classificationRate, s.classificationBurst)
	s.startupWriteWindowStart.Store(time.Now().UnixNano())
	s.wg.Go(func() {
		err := s.StartClassificationStation(ctx)
		if err != nil {
			s.reportClassifierError(ctx, fmt.Errorf("failed to start classification station: %w", err))
		}
	})
	if s.startupWriteWindow > 0 {
		s.wg.Go(func() {
			s.flushAfterWindow(ctx)
		})
	}
	// Pick up classification resets the CLI writes straight to the store
	// directory, and keep retrying them until the station accepts them.
	s.wg.Go(func() {
		s.watchStoreDir(ctx)
	})
	s.wg.Go(func() {
		s.requeueLoop(ctx, requeueRetryInterval)
	})
	s.wg.Go(func() {
		s.prepareTVRemuxes(ctx)
	})
}

// Wait blocks until all background goroutines spawned by Start and
// StartClassificationStation have exited. Call it after cancelling the store's
// context so deferred writes land on disk before shutdown proceeds.
func (s *store) Wait() {
	s.wg.Wait()
}

// generateID by creating a hash using sha256 on the contents of item.Path
func generateID(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()

	const chunk = 256
	b := make([]byte, chunk)
	var fileBytes []byte

	n, err := f.Read(b)
	if err == nil && n > 0 {
		fileBytes = append(fileBytes, b[:n]...)
	}

	fi, err := f.Stat()
	if err == nil && fi.Size() > chunk {
		endOff := fi.Size() - chunk
		if _, err := f.Seek(endOff, 0); err == nil {
			b2 := make([]byte, chunk)
			n2, err2 := f.Read(b2)
			if err2 == nil && n2 > 0 {
				fileBytes = append(fileBytes, b2[:n2]...)
			}
		}
	}

	sum := sha256.Sum256(fileBytes)
	return fmt.Sprintf("%x", sum)[:16]
}

func (s *store) store(i model.Item) error {
	s.cacheMu.Lock()
	// SetSkippable is the only path that changes stored segments
	// (skippablewriter.setskippable.5, K3). Every whole-item persist path here
	// (Store, UpdateMetadata, the classification delegator, the classification
	// resets) carries an item captured earlier, so keep the stored segments
	// instead of letting the stale value erase them. SetSkippable persists
	// through commitSkippable and never calls store.
	if existing, ok := s.cache[i.ID]; ok {
		i.Skippable = existing.Skippable
	}
	s.cache[i.ID] = i

	if s.isInStartupWriteWindow() {
		s.cacheMu.Unlock()
		s.dirtyMu.Lock()
		s.dirty[i.ID] = struct{}{}
		s.dirtyMu.Unlock()
		return nil
	}
	defer s.cacheMu.Unlock()

	return s.persistToDisk(i)
}

// persistToDisk writes the item to the on-disk JSON store. Caller must hold
// s.cacheMu.Lock().
func (s *store) persistToDisk(i model.Item) error {
	storePath := path.Join(s.storePath, i.ID)
	f, err := os.OpenFile(storePath, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("failed to open store: %w", err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var stored model.Item
	err = dec.Decode(&stored)
	if err != nil {
		ancli.Warnf(
			"failed to decode existing item: '%v', err: '%v'", i.Path, err,
		)
	} else {
		newJSON := debug.IndentedJsonFmt(i)
		storedJSON := debug.IndentedJsonFmt(stored)
		if newJSON == storedJSON {
			return nil
		} else {
			if s.debug {
				ancli.Noticef("new: %v", newJSON)
				ancli.Noticef("stored: %v", storedJSON)
			}
			// Close and reopen so that file is properly truncated
			f.Close()
			f, err = os.OpenFile(storePath, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
			if err != nil {
				return fmt.Errorf("failed to open store: %w", err)
			}
		}
	}

	if err := json.NewEncoder(f).Encode(i); err != nil {
		return fmt.Errorf("failed to encode items: %w", err)
	}
	ancli.Noticef("updated store for '%v', path: '%v'", i.Name, storePath)
	return nil
}

func (s *store) isInStartupWriteWindow() bool {
	if s.startupWriteWindow <= 0 {
		return false
	}
	start := time.Unix(0, s.startupWriteWindowStart.Load())
	return time.Since(start) < s.startupWriteWindow
}

func (s *store) flushAfterWindow(ctx context.Context) {
	select {
	case <-ctx.Done():
	case <-time.After(s.startupWriteWindow):
	}
	s.flushDirty()
}

func (s *store) flushDirty() {
	s.dirtyMu.Lock()
	if len(s.dirty) == 0 {
		s.dirtyMu.Unlock()
		return
	}
	keys := make([]string, 0, len(s.dirty))
	for k := range s.dirty {
		keys = append(keys, k)
	}
	s.dirty = make(map[string]struct{})
	s.dirtyMu.Unlock()

	ancli.Noticef("flushing %v deferred store writes", len(keys))
	for _, id := range keys {
		s.cacheMu.RLock()
		item, ok := s.cache[id]
		s.cacheMu.RUnlock()
		if !ok {
			continue
		}
		s.cacheMu.Lock()
		if err := s.persistToDisk(item); err != nil {
			ancli.Errf("flush: failed to write %v: %v", id, err)
		}
		s.cacheMu.Unlock()
	}
	ancli.Noticef("flush complete: %v items written", len(keys))
}

// Store adds or updates an item.
//
//	(store.store.1) When the incoming item has an empty ID and resolves to an
//	existing stored item, the update keeps the stored ID and metadata while
//	taking the incoming Size and ModTime. (S8)
func (s *store) Store(ctx context.Context, i model.Item) error {
	hadID := i.ID != ""
	if i.ID == "" {
		i.ID = generateID(i.Path)
	}
	s.cacheMu.RLock()
	existingItem, exists := s.cache[i.ID]
	s.cacheMu.RUnlock()

	if exists {
		// Only keep path if the item when it exists
		// yet new item lacks generated ID. This is a cheap way of not
		// overwriting existing item on re-scan since the IDs
		// are deterministic. Although, since the file might have
		// been moved, update the path
		if !hadID {
			maybeNewPath := i.Path
			incomingSize, incomingModTime := i.Size, i.ModTime
			i = existingItem
			i.Path = maybeNewPath
			i.Size = incomingSize
			i.ModTime = incomingModTime
		}
		i.Metadata = existingItem.Metadata
		i.Skippable = existingItem.Skippable
	}
	if !exists {
		ancli.Noticef("registering new media: %v", i.Name)
	}

	if i.Metadata == nil && strings.Contains(i.MIMEType, "video") {
		if strings.Contains(i.MIMEType, "video") {
			err := s.handleVideoItem(&i)
			if err != nil {
				ancli.Errf("failed to handle video item, continuing. Error is: %v", err)
			}
		}
	}
	if strings.Contains(i.MIMEType, "image") {
		err := s.handleImageItem(&i)
		if err != nil {
			ancli.Errf("failed to handle image item, continuing. Error is: %v", err)
		}
		// Slight hack here, ideally thumbnail should be an models.Item and
		// thumbnail properties should be flattned into the same struct
		i.Thumbnail.ID = generateID(i.Thumbnail.Path)
	}

	return s.store(i)
}

func (s *store) Snapshot() (ret []model.Item) {
	s.cacheMu.RLock()
	defer s.cacheMu.RUnlock()
	for _, i := range s.cache {
		ret = append(ret, i)
	}
	return
}

func (s *store) GetItemByID(ID string) (model.Item, error) {
	snapshot := s.Snapshot()
	for _, s := range snapshot {
		if s.ID == ID {
			return s, nil
		}
	}
	return model.Item{}, fmt.Errorf("failed to find item with ID: %v", ID)
}

func (s *store) GetItemByName(name string) (model.Item, error) {
	snapshot := s.Snapshot()
	for _, s := range snapshot {
		if s.Name == name {
			return s, nil
		}
	}
	return model.Item{}, fmt.Errorf("failed to find item with name: %v", name)
}

// UpdateMetadata merges the supplied metadata JSON into the item's current
// metadata (top-level keys; supplied keys win) and persists the result. A
// partial object such as {"showName": "Stargate SG-1"} therefore preserves
// all other classified fields — agents can complete a missing field without
// re-supplying the full classification.
func (s *store) UpdateMetadata(item model.Item, metadata string) error {
	var incoming map[string]any
	if err := json.Unmarshal([]byte(metadata), &incoming); err != nil {
		return fmt.Errorf("failed to unmarshal metadata, invalid json: %w", err)
	}
	merged := map[string]any{}
	if item.Metadata != nil {
		if err := json.Unmarshal(*item.Metadata, &merged); err != nil {
			merged = map[string]any{}
		}
	}
	maps.Copy(merged, incoming)
	raw, err := json.Marshal(merged)
	if err != nil {
		return fmt.Errorf("failed to marshal merged metadata: %w", err)
	}
	item.Metadata = (*json.RawMessage)(&raw)
	return s.store(item)
}

// DeleteItem removes an item from the in-memory cache and deletes its on-disk
// JSON file. Returns nil if the file doesn't exist (already deleted).
func (s *store) DeleteItem(id string) error {
	s.cacheMu.Lock()
	delete(s.cache, id)
	s.cacheMu.Unlock()

	storePath := path.Join(s.storePath, id)
	if err := os.Remove(storePath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to remove store file: %w", err)
	}
	return nil
}
