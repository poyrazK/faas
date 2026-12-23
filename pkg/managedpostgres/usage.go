package managedpostgres

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sort"
	"time"
)

const (
	defaultUsageCollectionInterval = 5 * time.Minute
	defaultUsageBatchSize          = 20
	secondsPerHour                 = int64(time.Hour / time.Second)
	bytesPerGiB                    = int64(1 << 30)
	byteSecondsPerGiBHour          = secondsPerHour * bytesPerGiB
	// Recovery and correction replay share this per-database request budget.
	// Committed coverage resumes remaining recovery windows on the next run.
	maximumUsageWindowsPerSweep  = 24
	recentUsageCorrectionWindows = 3
	// unreportedFirstWindowTail bounds which first windows may settle at zero:
	// only a database created this close to its first window's end. Neon gives
	// no frame for a project that existed only seconds in an hour (production
	// 2026-12-03: created 14:59:52). A database created earlier waits for its
	// report, so a slow report is never zero-filled, and the most a settlement
	// can leave unmetered is this tail of one new database's first hour.
	unreportedFirstWindowTail = 10 * time.Minute
)

type UsageCollectionObservation struct {
	DatabaseID string
	Outcome    string
}

type UsageCollectionSummary struct {
	Discovered            int
	Recorded              int
	IncludedInSourceUsage int
	// SettledUnreported counts databases whose first or final window the
	// provider never reported and this sweep settled at zero.
	SettledUnreported int
	Deferred          int
	Enabled           bool
	CompletedAt       time.Time
}

// UsageSummary is the provider-neutral account usage read model. It contains
// only normalized meters and guardrail state; provider identifiers, rates,
// and credentials stay behind the registry boundary. The API layer can use
// this value for a customer-safe view while operators retain the raw ledger
// and policy for reconciliation.
type UsageSummary struct {
	Snapshot        UsageSnapshot
	EffectivePolicy UsagePolicy
	PolicyEnabled   bool
	Fresh           bool
	Exceeded        bool
	// DatabaseLimit is the account's effective reservation limit, the one
	// Create enforces; zero when it could not be resolved.
	DatabaseLimit int
}

type UsageCollectorOptions struct {
	Interval     time.Duration
	BatchSize    int
	Now          func() time.Time
	Logger       *slog.Logger
	Observe      func(UsageCollectionObservation)
	ObserveSweep func(UsageCollectionSummary, error)
	// ObserveIdleTail, when set, gets each scale-to-zero database's newly
	// collected latest window and its idle tail, read in a capped pass after
	// the sweep and AfterSweep (readIdleTails).
	ObserveIdleTail func(IdleTailObservation)
	// AfterSweep runs after every sweep, successful or not, on the
	// collector's goroutine (the compute cap enforcer, ADR-20261025094915).
	AfterSweep func(context.Context)
	// Exclusive, when set, is asked before every sweep. Only the process that
	// gets it collects and runs AfterSweep, so apid replicas neither duplicate
	// provider requests nor overwrite each other's quota writes.
	Exclusive func(context.Context) (release func(), acquired bool, err error)
	// NotifyAwake queues the weekly awake email for a recorded notice
	// (ADR-20261125231222); nil records and mails none.
	NotifyAwake func(context.Context, AwakeNotice) error
}

// UsageCollector imports complete provider windows into the durable ledger.
// It is intentionally independent from lifecycle reconciliation: a provider
// outage can defer accounting without mutating database state, and a lifecycle
// retry cannot double-count an already-recorded window.
type UsageCollector struct {
	registry     *Registry
	store        UsageStore
	policy       UsagePolicy
	interval     time.Duration
	batchSize    int
	now          func() time.Time
	logger       *slog.Logger
	observe      func(UsageCollectionObservation)
	observeSweep func(UsageCollectionSummary, error)
	afterSweep   func(context.Context)
	exclusive    func(context.Context) (func(), bool, error)

	// publishedUntil and liveDatabases are per sweep, by backend: how far the
	// provider has reported any database that still exists there, and how
	// many exist (hourPublished).
	publishedUntil map[string]time.Time
	liveDatabases  map[string]int

	idleTailObserver func(IdleTailObservation)
	// pendingIdleTails is the last Collect's work for readIdleTails.
	pendingIdleTails []pendingIdleTail
	// activityPrunedAt is when the last prune of recorded compute starts
	// ran.
	activityPrunedAt time.Time
	notifyAwake      func(context.Context, AwakeNotice) error
	// awakeNoticedAt is when the last awake notice pass ran.
	awakeNoticedAt time.Time
}

func NewUsageCollector(registry *Registry, store UsageStore, options UsageCollectorOptions) (*UsageCollector, error) {
	if registry == nil || store == nil {
		return nil, ErrInvalid
	}
	policy := registry.UsagePolicy()
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	if options.Interval == 0 {
		options.Interval = policy.CollectionInterval
		if options.Interval == 0 {
			options.Interval = defaultUsageCollectionInterval
		}
	}
	if options.BatchSize == 0 {
		options.BatchSize = defaultUsageBatchSize
	}
	if options.Interval < time.Minute || options.BatchSize < 1 || options.BatchSize > 100 {
		return nil, ErrInvalid
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	if options.Logger == nil {
		options.Logger = slog.Default()
	}
	return &UsageCollector{
		registry:     registry,
		store:        store,
		policy:       policy,
		interval:     options.Interval,
		batchSize:    options.BatchSize,
		now:          options.Now,
		logger:       options.Logger,
		observe:      options.Observe,
		observeSweep: options.ObserveSweep,
		afterSweep:   options.AfterSweep,
		exclusive:    options.Exclusive,

		idleTailObserver: options.ObserveIdleTail,
		notifyAwake:      options.NotifyAwake,
	}, nil
}

func (c *UsageCollector) Collect(ctx context.Context) (summary UsageCollectionSummary, sweepErr error) {
	ctx = WithBackgroundRequests(ctx)
	summary.Enabled = c.policy.Enabled
	defer func() {
		summary.CompletedAt = c.now().UTC()
		if c.observeSweep != nil {
			c.observeSweep(summary, sweepErr)
		}
	}()
	if !c.policy.Enabled {
		return summary, nil
	}
	now := c.now().UTC()
	to := now.Truncate(c.policy.Window)
	if to.IsZero() {
		return summary, ErrInvalid
	}
	// Build the sweep from paginated catalog rows and durable coverage. Retain
	// one work item per database so no page can replay corrections before a
	// later page has had its recovery turns.
	var work []*usageCollectionWork
	seen := make(map[string]bool)
	defer func() {
		sweepErr = errors.Join(sweepErr, c.finishUsageCollection(ctx, work, sweepErr, &summary))
	}()
	var after UsageDatabaseCursor
	for {
		if err := ctx.Err(); err != nil {
			return summary, err
		}
		databases, err := c.store.ListUsageDatabases(ctx, after, c.batchSize)
		if err != nil {
			return summary, err
		}
		for _, database := range databases {
			if err := ctx.Err(); err != nil {
				return summary, err
			}
			// Lifecycle writes can move an already-seen row beyond a later
			// keyset cursor. Keep one request budget per logical resource.
			if seen[database.ID] {
				continue
			}
			seen[database.ID] = true
			summary.Discovered++
			work = append(work, c.prepareUsageCollection(ctx, database, to))
		}
		if len(databases) < c.batchSize {
			break
		}
		last := databases[len(databases)-1]
		after = UsageDatabaseCursor{UpdatedAt: last.UpdatedAt, ID: last.ID}
	}
	// Oldest successful observations go first, with the catalog order breaking
	// ties. Unmetered databases precede metered ones; persisted observations
	// move recently successful work behind older observations after a restart.
	sort.SliceStable(work, func(i, j int) bool {
		return work[i].observedAt.Before(work[j].observedAt)
	})
	c.startPublication(work)
	err := c.collectUsageRounds(ctx, work, now, false)
	c.queueIdleTails(work)
	if err != nil {
		return summary, err
	}
	// Exhaust every eligible recovery turn before any correction request.
	// Databases with unfinished recovery cannot replay older windows.
	return summary, c.collectUsageRounds(ctx, work, now, true)
}

type usageCollectionWork struct {
	database    Database
	backend     Backend
	from        time.Time
	replayFrom  time.Time
	replayUntil time.Time
	observedAt  time.Time
	to          time.Time
	completed   bool
	// finalWindowOpen marks a deleted database whose final window has not
	// closed: to stops at the last closed window and the database is not yet
	// complete.
	finalWindowOpen bool
	discover        bool
	requests        int
	included        bool
	err             error
	// latest is the database's latest closed window when this sweep
	// collected it for the first time.
	latest *Usage
	// collectedUntil is the database's durable coverage when the sweep began.
	collectedUntil time.Time
	// unreportedFrom, when set, is a first or final window the provider
	// reported nothing for (edgeWindowUnreported). It waits, without another
	// request, for evidence that the provider has published the hour
	// (settleUnreported).
	unreportedFrom time.Time
	// settled marks an edge window this sweep's main rounds settled at zero.
	settled bool
	// live marks a database startPublication counted as still existing on
	// its backend, so hourPublished can leave it out of "another database".
	live bool
}

func (c *UsageCollector) prepareUsageCollection(ctx context.Context, database Database, to time.Time) *usageCollectionWork {
	work := &usageCollectionWork{database: database, to: to}
	backend, err := c.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		work.err = ErrUnavailable
		return work
	}
	work.backend = backend
	if database.ProviderResourceID == "" {
		// An old unknown tombstone has no identity-based shutdown evidence.
		// Discovery must not promote its logical deletion time to settlement.
		if database.State == StateDeleted || database.LeaseUntil.After(c.now()) {
			work.err = ErrUsageStale
			return work
		}
		// Identity recovery gets one provider turn in the same fleet rounds
		// and request budget as window recovery, after catalog preparation.
		work.discover = true
		return work
	}
	if database.RestoreSourceDatabaseID != "" && backend.Capabilities.RestoreUsageIncludedInSource {
		// A restore descendant shares its root's aggregate and accounting
		// endpoint, never an independent provider request or shutdown window.
		work.included = true
		work.err = c.recordSharedUsage(ctx, database)
		return work
	}
	if database.State == StateDeleted {
		if database.DeletedAt == nil {
			work.err = ErrUsageStale
			return work
		}
		work.to = usageEnd(*database.DeletedAt, c.policy.Window)
		if work.to.IsZero() {
			work.err = ErrUsageStale
			return work
		}
		// Never ask the provider for a still-open final window, but collect
		// the windows that have closed before it. Skipping them left a
		// database deleted in the window after the one it was created in with
		// no coverage at all until its final window closed, which admission
		// reads as missing coverage: production 2026-11-17, every restore,
		// create and resize on the account was refused for an hour.
		if work.to.After(to) {
			work.to, work.finalWindowOpen = to, true
		}
	}
	progress, err := c.store.UsageProgress(ctx, database.AccountID, database.ID, c.policy.Window)
	if err != nil {
		work.err = err
		return work
	}
	work.observedAt = progress.ObservedAt
	work.collectedUntil = progress.CollectedUntil
	to = work.to
	// Keep replaying the final correction tail until every window has an
	// observation beyond the existing three-window correction horizon. Retained
	// tombstones remain in admission checks, but stop consuming provider calls.
	work.completed = database.State == StateDeleted && !work.finalWindowOpen && !progress.CollectedUntil.Before(to) &&
		!progress.CorrectionObservedAt.Before(to.Add(recentUsageCorrectionWindows*c.policy.Window))
	work.from = to.Add(-c.policy.Window)
	if !progress.CollectedUntil.IsZero() {
		work.from = progress.CollectedUntil
	} else if !database.CreatedAt.IsZero() {
		work.from = database.CreatedAt.UTC().Truncate(c.policy.Window)
	}
	if !work.from.Before(to) && progress.CollectedUntil.IsZero() {
		// Created in the window that is still open: no complete window is due
		// yet, so the database is current, as the admission snapshot already
		// treats it. Reporting it stale deferred every sweep until the hour
		// closed and fired FaasManagedPostgresUsageCollectionDeferred for each
		// new database (production 2026-11-16).
		work.from = to
		return work
	}
	collectedFrom := progress.CollectedFrom
	if collectedFrom.IsZero() {
		collectedFrom = work.from
	}
	// Replay only windows established before this sweep. Recovery must not
	// fetch a new window and immediately request it again as a correction.
	work.replayUntil = work.from
	if work.replayUntil.After(to) {
		work.replayUntil = to
	}
	work.replayFrom = to.Add(-recentUsageCorrectionWindows * c.policy.Window)
	if work.replayFrom.Before(collectedFrom) {
		work.replayFrom = collectedFrom
	}
	// Providers revise recent windows over hours, and their consumption APIs
	// are rate limited per account (Neon: about 50 requests a minute). Replay
	// the correction tail at most once per window: replaying it every sweep
	// cost three requests per database per sweep and capped the fleet near 80
	// databases.
	if progress.CorrectionObservedAt.After(c.now().Add(-c.policy.Window)) {
		work.replayUntil = work.replayFrom
	}
	return work
}

func (c *UsageCollector) collectUsageRounds(ctx context.Context, work []*usageCollectionWork, observedAt time.Time, corrections bool) error {
	rounds := maximumUsageWindowsPerSweep
	if corrections {
		rounds = recentUsageCorrectionWindows
	}
	// An edge window still waiting for evidence when the rounds end stays
	// unreported, and the database is deferred to a later sweep.
	defer func() {
		for _, item := range work {
			if !item.unreportedFrom.IsZero() {
				item.unreportedFrom, item.err = time.Time{}, ErrUsageNotReported
			}
		}
	}()
	for round := 0; round < rounds; round++ {
		attempted := false
		for _, item := range work {
			if item.err != nil || item.included || item.completed {
				continue
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if !item.unreportedFrom.IsZero() {
				// No new request: a later report of the hour, by another
				// database in this sweep, may settle it.
				if c.settleUnreported(ctx, item, corrections, observedAt) {
					attempted = true
				}
				continue
			}
			if item.requests >= maximumUsageWindowsPerSweep {
				continue
			}
			if item.discover {
				if !corrections {
					attempted = true
					item.requests++
					item.err = c.recoverUsageIdentity(ctx, item)
				}
				continue
			}
			from := item.from
			to := item.to
			if corrections {
				if from.Before(to) || !item.replayUntil.After(item.replayFrom) {
					continue
				}
				from = item.replayUntil.Add(-c.policy.Window)
			} else if !from.Before(to) {
				continue
			}
			attempted = true
			item.requests++
			var usage Usage
			usage, item.err = c.collectWindow(ctx, item.database, item.backend, from, from.Add(c.policy.Window), observedAt)
			if errors.Is(item.err, ErrUsageNotReported) && c.edgeWindowUnreported(item.database, from, from.Add(c.policy.Window)) {
				item.err, item.unreportedFrom = nil, from
				c.settleUnreported(ctx, item, corrections, observedAt)
				continue
			}
			if item.err == nil {
				c.notePublished(item.database.BackendID, from.Add(c.policy.Window))
			}
			if item.err == nil && !corrections && usage.Window.To.Equal(item.to) {
				item.latest = &usage
			}
			if item.err == nil {
				if corrections {
					item.replayUntil = from
				} else {
					item.from = from.Add(c.policy.Window)
				}
			}
		}
		if !attempted {
			break
		}
	}
	return ctx.Err()
}

func (c *UsageCollector) recoverUsageIdentity(ctx context.Context, work *usageCollectionWork) error {
	identity, err := discoverResource(ctx, work.backend.Provider, work.database)
	if errors.Is(err, ErrNotFound) {
		return ErrUsageStale
	}
	if err != nil {
		return err
	}
	if err := c.store.RecordDiscoveredResource(ctx, work.database, identity, c.now()); err != nil {
		return err
	}
	database := work.database
	database.ProviderResourceID = identity
	next := c.prepareUsageCollection(ctx, database, work.to)
	next.requests = work.requests
	*work = *next
	return work.err
}

func (c *UsageCollector) finishUsageCollection(ctx context.Context, work []*usageCollectionWork, interrupted error, summary *UsageCollectionSummary) error {
	var collectionErr error
	for _, item := range work {
		if item.err == nil && !item.included {
			pending := item.requests < maximumUsageWindowsPerSweep && item.replayUntil.After(item.replayFrom)
			if item.from.Before(item.to) || (interrupted != nil && pending && !item.completed) {
				item.err = ErrUsageStale
				if err := ctx.Err(); err != nil {
					item.err = err
				}
			}
		}
		outcome := "recorded"
		switch {
		case item.err != nil:
			outcome = "deferred"
			summary.Deferred++
			collectionErr = errors.Join(collectionErr, item.err)
		case item.included:
			outcome = "included_in_source"
			summary.IncludedInSourceUsage++
		case item.settled:
			outcome = metricsUsageSettledUnreported
			summary.SettledUnreported++
		default:
			summary.Recorded++
		}
		if c.observe != nil {
			c.observe(UsageCollectionObservation{DatabaseID: item.database.ID, Outcome: outcome})
		}
	}
	return collectionErr
}

func (c *UsageCollector) recordSharedUsage(ctx context.Context, database Database) error {
	source := database
	seen := map[string]bool{database.ID: true}
	for source.RestoreSourceDatabaseID != "" {
		if seen[source.RestoreSourceDatabaseID] {
			return ErrConflict
		}
		seen[source.RestoreSourceDatabaseID] = true
		var err error
		source, err = c.store.Get(ctx, database.AccountID, source.RestoreSourceDatabaseID)
		if err != nil {
			return err
		}
		if source.ProviderResourceID == "" || source.BackendID != database.BackendID || source.BackendFingerprint != database.BackendFingerprint {
			return ErrConflict
		}
	}
	return c.store.RecordSharedUsage(ctx, database.AccountID, database.ID, source.ID, c.policy.Window)
}

func (c *UsageCollector) collectWindow(ctx context.Context, database Database, backend Backend, from, to, observedAt time.Time) (Usage, error) {
	usage, err := backend.Provider.Usage(ctx, database.ProviderResourceID, UsageWindow{From: from, To: to})
	if errors.Is(err, ErrUsageNotReported) {
		// Kept apart from other unavailability: a deleted database's final
		// window may settle at zero (settleUnreported).
		return Usage{}, ErrUsageNotReported
	}
	if err != nil {
		return Usage{}, normalizeProviderError(err)
	}
	return c.recordWindow(ctx, database, backend, usage, from, to, observedAt)
}

// recordWindow validates one complete window and commits it to the ledger.
func (c *UsageCollector) recordWindow(ctx context.Context, database Database, backend Backend, usage Usage, from, to, observedAt time.Time) (Usage, error) {
	if err := usage.Validate(); err != nil {
		return Usage{}, ErrUnavailable
	}
	// PostgreSQL checkpoints can carry time.Local; compare instants rather
	// than time.Time's location pointer or monotonic clock representation.
	if !usage.Window.From.Equal(from) || !usage.Window.To.Equal(to) {
		return Usage{}, ErrUnavailable
	}
	for _, meter := range backend.Capabilities.UsageMeters {
		found := false
		for _, reading := range usage.Readings {
			if reading.Meter == meter {
				found = true
				break
			}
		}
		if !found {
			return Usage{}, ErrUnavailable
		}
	}
	records := make([]UsageRecord, 0, len(usage.Readings))
	for _, reading := range usage.Readings {
		cost, err := c.policy.Cost(reading)
		if err != nil {
			return Usage{}, err
		}
		record := UsageRecord{
			AccountID: database.AccountID, DatabaseID: database.ID,
			BackendID: database.BackendID, BackendFingerprint: database.BackendFingerprint,
			WindowFrom: from, WindowTo: to, ObservedAt: observedAt,
			Meter: reading.Meter, Quantity: reading.Quantity, CostMillicents: cost,
		}
		if err := record.Validate(); err != nil {
			return Usage{}, err
		}
		records = append(records, record)
	}
	if len(records) == 0 {
		return Usage{}, ErrUnavailable
	}
	if err := c.store.RecordUsage(ctx, records); err != nil {
		return Usage{}, err
	}
	return usage, nil
}

// edgeWindowUnreported reports whether a closed window the provider reported
// no consumption for is one at the edge of the database's life: the window it
// was created in, when it was created in that window's last
// unreportedFirstWindowTail, or a deleted database's final window. Neon
// reports nothing for the hour a project was deleted in (production
// 2026-11-27), nor for the hour of a project created in its last seconds
// (production 2026-12-03: an e2e database created at 14:59:52 got no 14:00
// frame). Without settling the window it never completes: every sweep
// deferred it, FaasManagedPostgresUsageCollectionStale fired, and admission
// refused the account's new databases as stale. Other windows, a first window
// included when the database was created earlier in it, always wait for a
// report.
func (c *UsageCollector) edgeWindowUnreported(database Database, from, to time.Time) bool {
	if c.now().Before(to) {
		return false
	}
	if created := database.CreatedAt; !created.IsZero() && from.Equal(created.UTC().Truncate(c.policy.Window)) &&
		!created.Before(to.Add(-unreportedFirstWindowTail)) {
		return true
	}
	if database.State != StateDeleted || database.DeletedAt == nil {
		return false
	}
	end := usageEnd(*database.DeletedAt, c.policy.Window)
	return !end.IsZero() && to.Equal(end)
}

// settleUnreported records a waiting edge window as zero once the provider
// has published that hour, and reports whether it acted. Neon bills from the
// same consumption data, so an hour it published without this project is
// zero on both sides. A provider that is merely slow or failing has published
// nothing for the hour, so the database waits rather than losing usage, and
// the correction tail asks for the window again, so a late report still
// replaces the zeros. Only the main rounds count and log a settlement; a
// correction that settles the same window again only confirms it.
func (c *UsageCollector) settleUnreported(ctx context.Context, item *usageCollectionWork, corrections bool, observedAt time.Time) bool {
	from := item.unreportedFrom
	to := from.Add(c.policy.Window)
	if !c.hourPublished(item, to) {
		return false
	}
	item.unreportedFrom = time.Time{}
	if _, item.err = c.recordWindow(ctx, item.database, item.backend, unreportedUsage(item.backend, from, to), from, to, observedAt); item.err != nil {
		return true
	}
	if corrections {
		item.replayUntil = from
		return true
	}
	item.from, item.settled = to, true
	c.logger.Info("managed postgres usage settled an unreported first or final window",
		"database_id", item.database.ID, "window_from", from, "window_to", to)
	return true
}

// startPublication seeds, per backend, how far the provider has reported
// databases that still exist there, from their durable coverage. A deleted
// database's coverage may hold settled zeros, so it is never evidence. A live
// database's may too, but only for a first window settled once the hour was
// published (hourPublished), so it adds no hour not already published or past
// the correction horizon.
func (c *UsageCollector) startPublication(work []*usageCollectionWork) {
	c.publishedUntil, c.liveDatabases = map[string]time.Time{}, map[string]int{}
	for _, item := range work {
		if item.included || item.err != nil || item.database.State == StateDeleted {
			continue
		}
		item.live = true
		c.liveDatabases[item.database.BackendID]++
		c.notePublished(item.database.BackendID, item.collectedUntil)
	}
}

// notePublished raises a backend's published hour after a real report.
func (c *UsageCollector) notePublished(backendID string, until time.Time) {
	if until.After(c.publishedUntil[backendID]) {
		c.publishedUntil[backendID] = until
	}
}

// hourPublished reports whether the provider has published the window ending
// at to for item's database: another database on the backend has a report
// through it. With no other database there to report, the database itself
// included when it is live (its later windows wait behind this one), the
// correction horizon is the longest a report is worth waiting for.
func (c *UsageCollector) hourPublished(item *usageCollectionWork, to time.Time) bool {
	backendID := item.database.BackendID
	if !c.publishedUntil[backendID].Before(to) {
		return true
	}
	others := c.liveDatabases[backendID]
	if item.live {
		others--
	}
	return others <= 0 && !c.now().Before(to.Add(recentUsageCorrectionWindows*c.policy.Window))
}

// unreportedUsage is a zero reading for every meter the backend promises, so
// the settled window passes the same completeness checks as a reported one.
func unreportedUsage(backend Backend, from, to time.Time) Usage {
	readings := make([]MeterReading, 0, len(backend.Capabilities.UsageMeters))
	for _, meter := range backend.Capabilities.UsageMeters {
		readings = append(readings, MeterReading{Meter: meter})
	}
	return Usage{Window: UsageWindow{From: from, To: to}, Readings: readings}
}

func (c *UsageCollector) Run(ctx context.Context) error {
	if !c.policy.Enabled {
		return nil
	}
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		c.sweep(ctx)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

// sweep runs one collection and AfterSweep, if this process holds the
// exclusive sweep.
func (c *UsageCollector) sweep(ctx context.Context) {
	if c.exclusive != nil {
		release, acquired, err := c.exclusive(ctx)
		if err != nil {
			if ctx.Err() == nil {
				c.logger.Warn("managed postgres usage sweep lock unavailable", "error", err)
			}
			return
		}
		if !acquired {
			return
		}
		defer release()
	}
	if _, err := c.Collect(ctx); err != nil && ctx.Err() == nil {
		c.logger.Warn("managed postgres usage collection sweep failed", "error", err)
	}
	if c.afterSweep != nil && ctx.Err() == nil {
		c.afterSweep(ctx)
	}
	c.readIdleTails(ctx)
}

// Admit rejects new database reservations when the account's observed usage
// is stale or has crossed any configured monthly safety ceiling. It is a
// fail-closed control-plane guard, not a customer invoice calculation.
func (p UsagePolicy) Admit(ctx context.Context, store UsageStore, accountID string, now time.Time) error {
	return p.AdmitWithCeilings(ctx, store, accountID, now, UsageCeilings{})
}

// AdmitWithCeilings applies both the operator COGS policy and the account's
// plan entitlement before a new reservation is persisted. Existing named
// resources remain idempotent in Service.Create; only new reservations are
// blocked when observations are stale or a ceiling has been reached.
func (p UsagePolicy) AdmitWithCeilings(ctx context.Context, store UsageStore, accountID string, now time.Time, ceilings UsageCeilings) error {
	return p.admit(ctx, store, accountID, now, ceilings, false)
}

// AdmitRestoreWithCeilings is AdmitWithCeilings for a customer's restore. A
// restore is recovery, so readings that are only late do not refuse it; usage
// at a ceiling and accounting whose identity is unknown still do
// (ADR-20261222122624).
func (p UsagePolicy) AdmitRestoreWithCeilings(ctx context.Context, store UsageStore, accountID string, now time.Time, ceilings UsageCeilings) error {
	return p.admit(ctx, store, accountID, now, ceilings, true)
}

func (p UsagePolicy) admit(ctx context.Context, store UsageStore, accountID string, now time.Time, ceilings UsageCeilings, allowLate bool) error {
	if !p.Enabled {
		return nil
	}
	if store == nil || accountID == "" || now.IsZero() {
		return ErrInvalid
	}
	p = p.WithCeilings(ceilings)
	snapshot, err := store.UsageSnapshot(ctx, accountID, monthStart(now))
	if err != nil {
		return ErrUnavailable
	}
	if snapshot.Stale(p, now.UTC()) && (!allowLate || !snapshot.onlyLate(p, now.UTC())) {
		return ErrUsageStale
	}
	if snapshot.Exceeds(p) {
		return ErrUsageLimitReached
	}
	return nil
}

// UsageSummary returns the current UTC-month snapshot for one account. Plan
// ceilings are supplied by the caller and intersected with the operator
// policy before freshness and budget state are evaluated, keeping this seam
// independent of plan names and provider billing models.
func (s *Service) UsageSummary(ctx context.Context, accountID string, now time.Time, ceilings UsageCeilings) (UsageSummary, error) {
	if s == nil || s.registry == nil || s.store == nil {
		return UsageSummary{}, ErrUnavailable
	}
	if accountID == "" || now.IsZero() {
		return UsageSummary{}, ErrInvalid
	}
	store, ok := s.store.(UsageStore)
	if !ok {
		return UsageSummary{}, ErrUnavailable
	}
	now = now.UTC()
	snapshot, err := store.UsageSnapshot(ctx, accountID, monthStart(now))
	if err != nil {
		return UsageSummary{}, err
	}
	policy := s.registry.UsagePolicy().WithCeilings(ceilings)
	summary := UsageSummary{
		Snapshot:        snapshot,
		EffectivePolicy: policy,
		PolicyEnabled:   policy.Enabled,
		Fresh:           policy.Enabled && !snapshot.Stale(policy, now),
		Exceeded:        snapshot.Exceeds(policy),
	}
	if limit, err := s.reservationLimit(ctx, accountID); err == nil {
		summary.DatabaseLimit = limit
	}
	return summary, nil
}

// EffectiveComputeCeiling intersects a plan compute ceiling with the
// operator's usage policy, the same intersection admission and `postgres
// usage` apply. `postgres overage` reported the plan figure alone, so it
// promised 1,440,000 unit-seconds while admission stopped at the operator's
// 36,000 (ChronoLake finding 18).
func (s *Service) EffectiveComputeCeiling(plan int64) int64 {
	if s == nil || s.registry == nil {
		return plan
	}
	policy := s.registry.UsagePolicy()
	if !policy.Enabled {
		return plan
	}
	return policy.WithCeilings(UsageCeilings{MaxMonthlyComputeUnitSeconds: plan}).MaxMonthlyComputeUnitSeconds
}

// EnforcedDatabaseLimit caps a plan's database maximum by the reservation
// limit Create enforces, so usage reports the same limit as capabilities when
// the operator holds accounts below their plan.
func (s UsageSummary) EnforcedDatabaseLimit(planMax int) int {
	if s.DatabaseLimit > 0 && s.DatabaseLimit < planMax {
		return s.DatabaseLimit
	}
	return planMax
}

func (p UsagePolicy) Cost(reading MeterReading) (int64, error) {
	if reading.Quantity < 0 {
		return 0, ErrInvalid
	}
	var rate, denominator int64
	switch reading.Meter {
	case MeterComputeUnitSeconds:
		rate, denominator = p.ComputeUnitHourMillicents, secondsPerHour
	case MeterStorageByteSeconds:
		rate, denominator = p.StorageGiBHourMillicents, byteSecondsPerGiBHour
	case MeterHistoryByteSeconds, MeterSnapshotByteSeconds:
		// Snapshots cost the provider less than restore history; the
		// operator's estimate uses the history rate, an upper bound.
		rate, denominator = p.HistoryGiBHourMillicents, byteSecondsPerGiBHour
	case MeterEgressBytes:
		rate, denominator = p.EgressGiBMillicents, bytesPerGiB
	default:
		return 0, nil
	}
	if rate == 0 || reading.Quantity == 0 {
		return 0, nil
	}
	if reading.Quantity > math.MaxInt64/rate {
		return 0, ErrUnavailable
	}
	total := reading.Quantity * rate
	quotient := total / denominator
	if total%denominator != 0 {
		quotient++
	}
	return quotient, nil
}

func addUsage(current, delta int64) (int64, error) {
	if delta < 0 || current > math.MaxInt64-delta {
		return 0, ErrUnavailable
	}
	return current + delta, nil
}

func monthStart(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}
