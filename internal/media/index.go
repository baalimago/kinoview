package media

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"time"

	"github.com/baalimago/go_away_boilerplate/pkg/ancli"
	"github.com/baalimago/go_away_boilerplate/pkg/misc"
	"github.com/baalimago/kinoview/internal/agents"
	"github.com/baalimago/kinoview/internal/agents/troupe"
	"github.com/baalimago/kinoview/internal/loghandler"
	"github.com/baalimago/kinoview/internal/media/suggestions"
	int_watcher "github.com/baalimago/kinoview/internal/media/watcher"
	"github.com/baalimago/kinoview/internal/model"
	"github.com/baalimago/kinoview/internal/series"
)

type Storage interface {
	// Setup a storage and return a channel for errors if successful or
	// or an error explaining why it failed
	Setup(ctx context.Context) (<-chan error, error)
	// Start any internal routines
	Start(ctx context.Context)
	// Store some item, return error on failure
	Store(ctx context.Context, i model.Item) error
	// Snapshot of the current item state. Thread safe, returns a copy of cache.
	Snapshot() []model.Item
	ListHandlerFunc() http.HandlerFunc
	VideoHandlerFunc() http.HandlerFunc
	ImageHandlerFunc() http.HandlerFunc
	StreamListHandlerFunc() http.HandlerFunc
	StreamHandlerFunc() http.HandlerFunc
}

type watcher interface {
	// Setup a watcher, returning its update channel and error channel. If error is not nil
	// the setup has failed. The error channel will propagate errors back to parent routine
	// where severity of issue may be handled
	Setup(ctx context.Context) (<-chan model.Item, <-chan error, error)

	// Watch the path, error on catastrophic failure to start
	// Will propagate errors via error cannel from Setup
	Watch(ctx context.Context, path string) error

	// Close releases any OS resources (e.g. inotify instances) held by the
	// watcher. Idempotent.
	Close() error
}

// errorListener is slightly overengineered. But we don't care about that
// this is fine.
type errorListener struct {
	// stopContext function to cancel the errorListener whenever
	// we wish to deregister it
	stopContext func()
	name        string
	in          <-chan error
	out         chan<- error
}

func (el *errorListener) start(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-el.in:
			// The consumer of out is Indexer.Start, which returns on ctx
			// cancel; the hand-off must be droppable or the listener parks
			// on an unread channel forever.
			select {
			case el.out <- fmt.Errorf("%v: %w", el.name, e):
			case <-ctx.Done():
				return
			}
		}
	}
}

type disconnectReason string

const (
	reasonSocketError disconnectReason = "socketError"
	reasonPingFailed  disconnectReason = "pingFailed"
	reasonPongTimeout disconnectReason = "pongTimeout"
	reasonConnect     disconnectReason = "connect"
)

type Indexer struct {
	watchPath string
	watcher   watcher
	store     Storage

	// Agents
	recommender           agents.Recommender
	butler                agents.Butler
	concierge             agents.Concierge
	conciergeStartupDelay time.Duration
	conciergeInterval     time.Duration
	conciergeCacheDir     string
	conciergeTimeout      time.Duration

	// The troupe (phase 9): the generation facade and the play API. All three
	// are nil when the troupe is disabled (no notebook or no -troupe) —
	// the troupe routes then stay unmounted and the API answers 404.
	troupe         generationTrigger
	troupeLibrary  *troupe.PlayLibrary
	troupeFeedback *troupe.FeedbackWriter

	// audience carries one buffered proof that somebody opened the app since
	// the loop last looked. It is the troupe's only trigger: a generation runs
	// when the audience channel holds a signal and the facade's cooldown
	// allows it, so an idle server spends nothing.
	audience chan struct{}

	// The series scan pipeline: fingerprint, scan and frame render. The
	// skippable read route holds no reference to any of them — GET
	// /skippable/{id} serves the stored segments only. (route.getskippable.4)
	seriesFingerprinter series.Fingerprinter
	seriesScanner       series.Scanner
	seriesRenderer      series.FrameRenderer

	// Agent support managers
	clientContextMgr agents.ClientContextManager
	suggestions      *suggestions.Manager

	// websocket health/heartbeat tuning (mainly for tests)
	heartbeatInterval time.Duration
	pongTimeout       time.Duration
	pingWriteTimeout  time.Duration

	// Butler cascade rate-limiting
	butlerDebounce       time.Duration
	butlerCacheTTL       time.Duration
	pongGrace            time.Duration
	butlerLastCascadeAt  time.Time
	butlerInFlight       bool
	butlerRerunRequested bool
	butlerRerunConsumed  bool
	butlerClosed         bool
	cascadeWG            sync.WaitGroup
	butlerMu             sync.Mutex
	clock                func() time.Time

	// cascadeGen is bumped every time triggerCascade starts a fresh cascade
	// (i.e. when butlerInFlight was false). The cascade goroutine captures
	// the generation and only manages its own flight slot — preventing a
	// fast cascade from completing before queued callers have signalled,
	// which would otherwise spawn extra cascades.
	cascadeGen atomic.Int64

	// Suggestions event broadcast to connected websocket clients
	suggestionSubscribersMu sync.Mutex
	suggestionSubscribers   []chan model.SuggestionsPayload
	wsWriteMu               sync.Mutex // serializes writes across all websocket connections

	fileUpdates   <-chan model.Item
	errorChannels map[string]errorListener
	errorUpdates  chan error
}

type IndexerOption func(*Indexer)

func WithStorage(s Storage) IndexerOption {
	return func(i *Indexer) {
		i.store = s
	}
}

func WithWatchPath(watchPath string) IndexerOption {
	return func(i *Indexer) {
		i.watchPath = watchPath
	}
}

func WithRecommender(r agents.Recommender) IndexerOption {
	return func(i *Indexer) {
		i.recommender = r
	}
}

func WithButler(b agents.Butler) IndexerOption {
	return func(i *Indexer) {
		i.butler = b
	}
}

func WithConcierge(c agents.Concierge) IndexerOption {
	return func(i *Indexer) {
		i.concierge = c
	}
}

// WithTroupe sets the generation facade: the server's generation loop calls
// Prepare when a visitor opens the app and the hardcoded daily cooldown
// allows it, and the play API is mounted when the library is set too. Nil
// disables the troupe entirely — a typed nil must not land in the interface,
// or the loop's nil check would pass and the goroutine would dereference it.
func WithTroupe(t *troupe.Troupe) IndexerOption {
	return func(i *Indexer) {
		if t == nil {
			return
		}
		i.troupe = t
	}
}

// WithTroupeLibrary sets the read-only play view the play API serves from.
// Nil leaves the API unmounted (404).
func WithTroupeLibrary(l *troupe.PlayLibrary) IndexerOption {
	return func(i *Indexer) {
		i.troupeLibrary = l
	}
}

// WithTroupeFeedback sets the audience feedback gate the feedback handler
// writes through. Nil leaves the endpoint unmounted (404).
func WithTroupeFeedback(w *troupe.FeedbackWriter) IndexerOption {
	return func(i *Indexer) {
		i.troupeFeedback = w
	}
}

func WithConciergeStartupDelay(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.conciergeStartupDelay = d
	}
}

// WithConciergeInterval sets the interval between concierge runs.
func WithConciergeInterval(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.conciergeInterval = d
	}
}

// WithConciergeCacheDir sets the directory where the concierge last-run
// timestamp is persisted.
func WithConciergeCacheDir(dir string) IndexerOption {
	return func(i *Indexer) {
		i.conciergeCacheDir = dir
	}
}

// WithConciergeTimeout sets the wall-clock cap for a single concierge run. A
// run stuck on a looping model (endless reasoning stream) is aborted after
// this duration; the next run happens at the next interval. Zero disables the
// cap.
func WithConciergeTimeout(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.conciergeTimeout = d
	}
}

func WithSuggestionsManager(s *suggestions.Manager) IndexerOption {
	return func(i *Indexer) {
		i.suggestions = s
	}
}

func WithClientContextManager(m agents.ClientContextManager) IndexerOption {
	return func(i *Indexer) {
		i.clientContextMgr = m
	}
}

// WithHeartbeatConfig allows overriding ping interval and timeouts.
// Zero/negative values keep defaults.
func WithHeartbeatConfig(interval, pongTimeout, pingWriteTimeout time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.heartbeatInterval = interval
		i.pongTimeout = pongTimeout
		i.pingWriteTimeout = pingWriteTimeout
	}
}

// WithButlerDebounce sets the minimum interval between butler suggestion
// cascades. Triggers inside the window are dropped. A zero value disables
// debounce (single-flight still applies).
func WithButlerDebounce(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.butlerDebounce = d
	}
}

// WithButlerCacheTTL sets how long a cached suggestion set is served before
// the butler is re-queried. A zero value disables caching entirely.
func WithButlerCacheTTL(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.butlerCacheTTL = d
	}
}

// WithPongGrace sets the grace period after a pong timeout before a
// disconnect cascade fires. If the client sends a pong within this window
// the cascade is cancelled.
func WithPongGrace(d time.Duration) IndexerOption {
	return func(i *Indexer) {
		i.pongGrace = d
	}
}

// withClock sets the time source for debounce checks. Only exported for
// tests; the server uses time.Now.
func withClock(fn func() time.Time) IndexerOption {
	return func(i *Indexer) {
		i.clock = fn
	}
}

func NewIndexer(opts ...IndexerOption) (*Indexer, error) {
	w, err := int_watcher.NewRecursiveWatcher()
	if err != nil {
		return nil, fmt.Errorf("failed to create recursive watcher: %w", err)
	}
	i := &Indexer{
		watcher:           w,
		clock:             time.Now,
		pongGrace:         defaultPongGrace,
		conciergeInterval: 6 * time.Hour,
		conciergeTimeout:  10 * time.Minute,
		audience:          make(chan struct{}, 1),
		errorChannels:     make(map[string]errorListener),
		errorUpdates:      make(chan error, 1000),
	}

	for _, opt := range opts {
		opt(i)
	}

	if i.suggestions == nil {
		sm, err := suggestions.NewManager("")
		if err != nil {
			return nil, fmt.Errorf("failed to create suggestions manager: %w", err)
		}
		i.suggestions = sm
	}

	return i, nil
}

func (i *Indexer) registerErrorChannel(ctx context.Context, subRoutineName string, errChan <-chan error) error {
	_, exists := i.errorChannels[subRoutineName]
	if exists {
		return fmt.Errorf("error channel with name '%v' already exists", subRoutineName)
	}

	errChanCtx, errChanCtxCancel := context.WithCancel(ctx)
	errL := errorListener{
		name:        subRoutineName,
		stopContext: errChanCtxCancel,
		in:          errChan,
		out:         i.errorUpdates,
	}
	go errL.start(errChanCtx)

	i.errorChannels[subRoutineName] = errL

	return nil
}

func (i *Indexer) Setup(ctx context.Context) error {
	if i.store == nil {
		return errors.New("store must be set, please create Indexer with some store")
	}
	storeErrors, err := i.store.Setup(ctx)
	if err != nil {
		return fmt.Errorf("setup store: %w", err)
	}

	fileUpdates, watcherErrors, err := i.watcher.Setup(ctx)
	if err != nil {
		return fmt.Errorf("setup watcher: %w", err)
	}

	if i.recommender != nil {
		recSetupErr := i.recommender.Setup(ctx)
		if recSetupErr != nil {
			ancli.Errf("failed to setup recommender, recommendations wont work. Err: %v", recSetupErr)
		}
	}

	if i.butler != nil {
		butlerSetupErr := i.butler.Setup(ctx)
		if butlerSetupErr != nil {
			ancli.Errf("failed to setup butler: %v", butlerSetupErr)
		}
	}

	if i.concierge != nil {
		conciergeSetupErr := i.concierge.Setup(ctx)
		if conciergeSetupErr != nil {
			ancli.Errf("failed to setup concierge: %v", conciergeSetupErr)
			// Reset concirege as its broken, this is a flag to not attempt to use it downstream
			i.concierge = nil
		}
	}

	i.fileUpdates = fileUpdates
	err = i.registerErrorChannel(ctx, "watcher", watcherErrors)
	if err != nil {
		return fmt.Errorf("failed to add watcher error chan: %w", err)
	}

	err = i.registerErrorChannel(ctx, "store", storeErrors)
	if err != nil {
		return fmt.Errorf("failed to add store error chan: %w", err)
	}

	ancli.Okf("indexer.Setup OK")
	return nil
}

func (i *Indexer) handleNewItem(ctx context.Context, item model.Item) error {
	if misc.Truthy(os.Getenv("DEBUG_NEW_ITEMS")) {
		ancli.Noticef("found: %v", item.Path)
	}
	err := i.store.Store(ctx, item)
	if err != nil {
		return fmt.Errorf("Indexer failed to handle new item: %w", err)
	}
	return nil
}

func (i *Indexer) Start(ctx context.Context) error {
	if i.store != nil {
		i.store.Start(ctx)
	}
	if i.fileUpdates == nil {
		return errors.New("fileUpdates must not be nil. Please run Setup")
	}
	watcherErrChan := make(chan error)
	go func() {
		watcherErrChan <- i.watcher.Watch(ctx, i.watchPath)
	}()

	storeErrChan := make(chan error)

	go func() {
		for {
			select {
			case <-ctx.Done():
				close(storeErrChan)
				return
			case bareItem := <-i.fileUpdates:
				err := i.handleNewItem(ctx, bareItem)
				if err != nil {
					storeErrChan <- err
				}
			}
		}
	}()

	if i.concierge != nil {
		conciergeErrChan := make(chan error, 1)
		i.registerErrorChannel(ctx, "concierge", conciergeErrChan)
		go i.runConciergeLoop(ctx, conciergeErrChan)
	}
	if i.troupe != nil {
		go i.runTroupeLoop(ctx)
	}

	for {
		select {
		case err := <-i.errorUpdates:
			ancli.Errf("indexer subroutine err: %v", err)
		case err := <-watcherErrChan:
			if err != nil {
				return fmt.Errorf("Start got watcher err: %w", err)
			}
		case err := <-storeErrChan:
			if err != nil {
				return fmt.Errorf("Start got store err: %w", err)
			}
		case <-ctx.Done():
			return nil
		}
	}
}

// Close releases the filesystem watcher created by NewIndexer. Safe to call
// after Start has returned: Watch closes the underlying watcher on return, and
// recursiveWatcher.Close is idempotent.
func (i *Indexer) Close() error {
	i.butlerMu.Lock()
	i.butlerClosed = true
	i.butlerMu.Unlock()
	i.cascadeWG.Wait()
	if i.watcher == nil {
		return nil
	}
	return i.watcher.Close()
}

// generationTrigger is the part of the troupe facade the generation loop
// drives: Warm materialises the notebook, Prepare runs at most one generation
// under the facade's own gates, and Cooldown is the hardcoded cadence.
// *troupe.Troupe implements it; the interface exists so the loop's trigger
// wiring is testable without a swarm.
type generationTrigger interface {
	Warm(ctx context.Context)
	Prepare(ctx context.Context, reason string) bool
	CooldownLeft() time.Duration
}

// runTroupeLoop is the background goroutine that schedules troupe
// generations. Warm materialises the notebook first; after the concierge's
// startup delay the loop waits for the audience signal — one buffered proof
// that somebody opened the app — and only then spends a generation. The
// facade's gates (single-flight + cooldown) remain the authority and name the
// rest that follows: the full cooldown after a start, the remainder after a
// refusal, so one proof spends one generation and a visitor who arrives
// before the cooldown ends is served at its end. Idle servers generate
// nothing (decision 13 as revised 2026-11-01: audience-triggered, daily;
// 2026-12-13-rpie-generation-stall).
func (i *Indexer) runTroupeLoop(ctx context.Context) {
	i.troupe.Warm(ctx)

	if !i.rest(ctx, i.conciergeStartupDelay) {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-i.audience:
		}
		// The proof stands until the gates admit it.
		for {
			started := i.troupe.Prepare(ctx, "audience")
			if !i.rest(ctx, i.troupe.CooldownLeft()) {
				return
			}
			if started {
				break
			}
		}
	}
}

// rest waits d or until the server stops, reporting which came first.
func (i *Indexer) rest(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// noteAudience records that somebody opened the app. The channel holds one
// signal, so a page refresh, a reconnect storm and a second tab all coalesce
// into the same proof: at least one visitor arrived since the loop last
// looked.
func (i *Indexer) noteAudience() {
	select {
	case i.audience <- struct{}{}:
	default:
	}
}

// TroupeHandler returns the /api/v1/troupe mux, or nil when the troupe is
// disabled — the serve wiring mounts it only then, so a missing notebook or
// model leaves the play API unmounted (404, decision: the troupe is gated on
// slivingdoc). `resolved` is a literal route matched before /play/{id}: it
// is a reserved path segment, never a play id (decision 20).
func (i *Indexer) TroupeHandler() http.Handler {
	if i.troupeLibrary == nil || i.troupeFeedback == nil {
		return nil
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/troupe/play", i.troupePlayIndexHandler())
	mux.HandleFunc("GET /api/v1/troupe/play/resolved", i.troupePlayResolvedHandler())
	mux.HandleFunc("GET /api/v1/troupe/play/{id}", i.troupePlayGetHandler())
	mux.HandleFunc("POST /api/v1/troupe/feedback", i.troupeFeedbackHandler())
	return mux
}

// runConciergeLoop is the background goroutine that schedules and executes
// concierge runs at the configured interval. On startup it reads the persisted
// last-run timestamp to avoid re-running after a restart within the interval.
func (i *Indexer) runConciergeLoop(ctx context.Context, errChan chan<- error) {
	do := func() {
		defer func() {
			if r := recover(); r != nil {
				ancli.Errf("concierge: panic recovered: %v", r)
			}
		}()
		ancli.Okf("Running concierge")
		// Bound each run so a looping model (endless reasoning stream, the
		// 2026-08-11 OOM root cause) cannot hold the loop open forever. The
		// timeout ctx is derived from the loop ctx, so server shutdown still
		// cancels promptly.
		runCtx := ctx
		cancel := func() {}
		if i.conciergeTimeout > 0 {
			runCtx, cancel = context.WithTimeout(ctx, i.conciergeTimeout)
		}
		_, err := i.concierge.Run(runCtx)
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			errChan <- err
		}
		// Always persist last-run to prevent crash-loop hot re-runs.
		i.writeConciergeLastRun()
	}

	now := i.clock()
	lastRun, err := i.readConciergeLastRun()

	var firstRunDelay time.Duration

	switch {
	case err != nil || lastRun.IsZero():
		// Never run before, or unreadable file. Apply startup delay.
		firstRunDelay = i.conciergeStartupDelay
		ancli.Noticef("concierge: no previous run recorded, scheduling first run after %v", firstRunDelay)
	case lastRun.After(now):
		// Clock skew: future timestamp. Treat as never-run.
		ancli.Warnf("concierge: last-run timestamp %v is in the future (now=%v), treating as never-run", lastRun, now)
		firstRunDelay = i.conciergeStartupDelay
	case now.Sub(lastRun) < i.conciergeInterval:
		// Within interval — skip initial run, schedule next at lastRun + interval.
		wait := i.conciergeInterval - now.Sub(lastRun)
		ancli.Noticef("concierge: last run at %v, next run in %v", lastRun, wait.Round(time.Second))
		// Wait, then run, then switch to ticker.
		if wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		do()
		if i.conciergeInterval <= 0 {
			ancli.Noticef("concierge: interval is %v, running once then stopping", i.conciergeInterval)
			return
		}
		tick := time.NewTicker(i.conciergeInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				do()
			}
		}
	default:
		// Past interval — run after startup delay.
		firstRunDelay = i.conciergeStartupDelay
		ancli.Noticef("concierge: last run at %v (elapsed %v > interval %v), scheduling after startup delay %v",
			lastRun, now.Sub(lastRun).Round(time.Second), i.conciergeInterval, firstRunDelay)
	}

	// First-run path: wait the startup delay, then run, then ticker.
	if firstRunDelay > 0 {
		select {
		case <-ctx.Done():
			return
		case <-time.After(firstRunDelay):
		}
	}
	do()
	if i.conciergeInterval <= 0 {
		// Zero or negative interval: run once then stop (no periodic runs).
		ancli.Noticef("concierge: interval is %v, running once then stopping", i.conciergeInterval)
		return
	}
	tick := time.NewTicker(i.conciergeInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			do()
		}
	}
}

// conciergeLastRunPath returns the path to the persisted last-run timestamp file.
func (i *Indexer) conciergeLastRunPath() string {
	return path.Join(i.conciergeCacheDir, "concierge_last_run")
}

// readConciergeLastRun reads the last-run timestamp. Returns zero time if the
// file does not exist or is unreadable.
func (i *Indexer) readConciergeLastRun() (time.Time, error) {
	if i.conciergeCacheDir == "" {
		return time.Time{}, nil
	}
	data, err := os.ReadFile(i.conciergeLastRunPath())
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339, string(data))
	if err != nil {
		return time.Time{}, fmt.Errorf("malformed last-run file: %w", err)
	}
	return t, nil
}

// writeConciergeLastRun persists the current time as the last-run timestamp.
func (i *Indexer) writeConciergeLastRun() {
	if i.conciergeCacheDir == "" {
		return
	}
	now := i.clock()
	err := os.WriteFile(i.conciergeLastRunPath(), []byte(now.Format(time.RFC3339)), 0o644)
	if err != nil {
		ancli.Errf("concierge: failed to write last-run file: %v", err)
	}
}

// subscribeSuggestions returns a channel that receives suggestions payloads
// when a cascade completes. Close the channel when done; the Indexer drops
// closed channels automatically on the next broadcast.
func (i *Indexer) subscribeSuggestions() chan model.SuggestionsPayload {
	ch := make(chan model.SuggestionsPayload, 1)
	i.suggestionSubscribersMu.Lock()
	i.suggestionSubscribers = append(i.suggestionSubscribers, ch)
	i.suggestionSubscribersMu.Unlock()
	return ch
}

// unsubscribeSuggestions removes a subscriber channel. Safe to call with a nil
// or already-closed channel.
func (i *Indexer) unsubscribeSuggestions(ch chan model.SuggestionsPayload) {
	if ch == nil {
		return
	}
	i.suggestionSubscribersMu.Lock()
	defer i.suggestionSubscribersMu.Unlock()
	for idx, sub := range i.suggestionSubscribers {
		if sub == ch {
			i.suggestionSubscribers = append(i.suggestionSubscribers[:idx], i.suggestionSubscribers[idx+1:]...)
			return
		}
	}
}

// broadcastSuggestions sends the payload to all active subscribers.
// Uses non-blocking sends; a slow consumer with a full buffer is skipped.
func (i *Indexer) broadcastSuggestions(payload model.SuggestionsPayload) {
	i.suggestionSubscribersMu.Lock()
	// Prune closed channels while we hold the lock.
	active := i.suggestionSubscribers[:0]
	for _, ch := range i.suggestionSubscribers {
		select {
		case ch <- payload:
			active = append(active, ch)
		default:
			// Consumer is slow or channel is closed; drop it.
			ancli.Warnf("broadcastSuggestions: dropping subscriber (buffer full or closed)")
		}
	}
	i.suggestionSubscribers = active
	i.suggestionSubscribersMu.Unlock()
}

func (i *Indexer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", i.store.ListHandlerFunc())
	mux.HandleFunc("/video/{id}", i.store.VideoHandlerFunc())
	mux.HandleFunc("/streams/{vid}", i.store.StreamListHandlerFunc())
	mux.HandleFunc("/streams/{vid}/stream/{stream_idx}", i.store.StreamHandlerFunc())
	if cueStore, ok := i.store.(interface {
		CueSheetHandlerFunc() http.HandlerFunc
		CueImageHandlerFunc() http.HandlerFunc
	}); ok {
		mux.HandleFunc("GET /streams/{vid}/cues/{stream_idx}", cueStore.CueSheetHandlerFunc())
		mux.HandleFunc("GET /streams/{vid}/cues/{stream_idx}/{image}", cueStore.CueImageHandlerFunc())
	}
	mux.HandleFunc("/image/{id}", i.store.ImageHandlerFunc())
	mux.HandleFunc("/recommend", i.recomendHandler())
	mux.HandleFunc("/suggestions", i.suggestionsHandler())
	mux.HandleFunc("/shows", i.showsHandler())
	// The skippable read route is mounted unconditionally: it answers whether
	// or not a skipper is configured. (route.getskippable.5)
	mux.HandleFunc("GET /skippable/{id}", i.skippableHandler())
	// The method-less pattern routes every non-GET method to the same handler,
	// so it answers its 405 instead of falling through to the "/" catch-all
	// store listing. (route.getskippable.3)
	mux.HandleFunc("/skippable/{id}", i.skippableHandler())
	mux.HandleFunc("/log", loghandler.Func())
	mux.HandleFunc("/ws", i.eventStream())
	return mux
}
