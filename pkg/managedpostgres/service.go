package managedpostgres

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/managedpostgres/pgerrors"
)

const (
	defaultLeaseDuration   = 2 * time.Minute
	defaultProviderTimeout = 30 * time.Second
	defaultPollInterval    = 15 * time.Second
	defaultStoreTimeout    = 5 * time.Second
)

type ServiceOptions struct {
	LeaseDuration   time.Duration
	ProviderTimeout time.Duration
	PollInterval    time.Duration
	// ProvisioningEnabled gates new databases.
	ProvisioningEnabled func() bool
	// OperationsEnabled gates work on databases that already exist: restore,
	// resize and finishing an admitted reservation (ADR-20261103091657). Nil
	// uses ProvisioningEnabled.
	OperationsEnabled func() bool
	// ProvisioningAllowed optionally narrows an enabled rollout to specific
	// accounts. It is intended for staging canaries; deletion remains
	// available regardless of this gate.
	ProvisioningAllowed func(context.Context, string) bool
	Now                 func() time.Time
	NewID               func() string
	NewLeaseToken       func() string
	Admit               func(context.Context, string) error
	// AdmitRestore, when set, replaces Admit for a restore a customer asked
	// for, alone or as a database switch's copy (ADR-20261222122624).
	// Branches, environment copies and restore drills use Admit.
	AdmitRestore      func(context.Context, string) error
	AdmitResize       func(context.Context, string, Spec) error
	AutoGrowAllowance func(context.Context, string) (int64, error)
	// MaxDatabasesPerAccount supplies the customer-specific reservation limit.
	// It is evaluated immediately before the store's atomic reservation so
	// plan entitlements remain race-safe while the service stays provider-neutral.
	MaxDatabasesPerAccount func(context.Context, string) (int, error)
	// MaxBranchesPerAccount supplies the usage subject's branch allowance
	// (ADR-20261106103654 amendment 1). Nil gives no allowance, so a
	// short-lived branch is refused.
	MaxBranchesPerAccount func(context.Context, string) (int, error)
	// FreePlan reports whether a usage subject is on the Free plan, for the
	// fleet's paid reserve. Nil reserves nothing.
	FreePlan func(context.Context, string) (bool, error)

	// AdmitScheduledRestoreDrill checks the current billing subject and
	// source spec when a recurring restore drill is configured or is due.
	AdmitScheduledRestoreDrill func(context.Context, string, Database) error
}

type Service struct {
	// queriesInFlight holds the IDs of databases running an agent query, so
	// each database runs at most one at a time in this process.
	queriesInFlight        sync.Map
	registry               *Registry
	store                  Store
	leaseDuration          time.Duration
	providerTimeout        time.Duration
	pollInterval           time.Duration
	provisioningEnabled    func() bool
	operationsEnabled      func() bool
	provisioningAllowed    func(context.Context, string) bool
	now                    func() time.Time
	newID                  func() string
	newLeaseToken          func() string
	admit                  func(context.Context, string) error
	admitRestore           func(context.Context, string) error
	admitResize            func(context.Context, string, Spec) error
	autoGrowAllowance      func(context.Context, string) (int64, error)
	maxDatabasesPerAccount func(context.Context, string) (int, error)
	maxBranchesPerAccount  func(context.Context, string) (int, error)
	freePlan               func(context.Context, string) (bool, error)

	admitScheduledRestoreDrill func(context.Context, string, Database) error

	// wakeStarter, when running, re-reads its app list after a database
	// opts in here.
	wakeStarter *WakeStarter

	// consoleLoginSealer seals a database task's console login
	// (SetConsoleLoginSealer).
	consoleLoginSealer CredentialSealer
}

// Registry is the provider registry the service places databases with; apid
// binds the live operator policy (managed_postgres_policy) to it.
func (s *Service) Registry() *Registry {
	if s == nil {
		return nil
	}
	return s.registry
}

// DefaultRegion returns the operator-configured placement used when a
// higher-level workflow does not ask for a specific region.
func (s *Service) DefaultRegion() string {
	if s == nil || s.registry == nil {
		return ""
	}
	return s.registry.DefaultRegion
}

type CreateRequest struct {
	AccountID string
	Name      string
	Spec      Spec
}

type RestoreDatabaseRequest struct {
	RecoveryRegion   string
	AccountID        string
	SourceDatabaseID string
	Name             string
	PointInTime      time.Time
	// SourceDefinition is an optional frozen environment-clone input. The
	// source must still have this provider identity, but later desired spec
	// edits cannot replace the captured target configuration.
	SourceDefinition *RestoreSourceDefinition
	// WithinLimit refuses the restore with ErrQuotaExceeded instead of
	// giving it the restore slot: a database switch's copy becomes the
	// app's database, and the slot's end would revoke its bindings.
	WithinLimit bool
	// Latest restores from the most recent point apid can name: its clock
	// minus LatestRestoreLag (ADR-20261106103654). PointInTime must be zero.
	// Repeating a latest restore adopts the copy of the same source and TTL
	// under that name, whatever point it was taken at.
	Latest bool
	// TTL, when set, ends the copy at its creation plus TTL: the branch
	// sweep purges it then. It must be within [MinBranchTTL, MaxBranchTTL].
	TTL time.Duration
}

type RestoreSourceDefinition struct {
	Spec                                              Spec
	BackendID, BackendFingerprint, ProviderResourceID string
	DataResourceID                                    string
}

func NewService(registry *Registry, store Store, options ServiceOptions) (*Service, error) {
	if registry == nil || store == nil {
		return nil, ErrInvalid
	}
	if options.LeaseDuration == 0 {
		options.LeaseDuration = defaultLeaseDuration
	}
	if options.ProviderTimeout == 0 {
		options.ProviderTimeout = defaultProviderTimeout
	}
	if options.PollInterval == 0 {
		options.PollInterval = defaultPollInterval
	}
	if options.ProvisioningEnabled == nil {
		options.ProvisioningEnabled = func() bool { return false }
	}
	if options.OperationsEnabled == nil {
		options.OperationsEnabled = options.ProvisioningEnabled
	}
	if options.ProvisioningAllowed == nil {
		options.ProvisioningAllowed = func(context.Context, string) bool { return true }
	}
	if options.LeaseDuration < time.Second || options.ProviderTimeout < time.Second || options.PollInterval < time.Second {
		return nil, ErrInvalid
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	if options.NewID == nil {
		options.NewID = uuid.NewString
	}
	if options.NewLeaseToken == nil {
		options.NewLeaseToken = uuid.NewString
	}
	if options.MaxDatabasesPerAccount == nil {
		options.MaxDatabasesPerAccount = func(context.Context, string) (int, error) {
			return registry.MaxDatabasesPerAccount(), nil
		}
	}
	return &Service{
		registry:               registry,
		store:                  store,
		leaseDuration:          options.LeaseDuration,
		providerTimeout:        options.ProviderTimeout,
		pollInterval:           options.PollInterval,
		provisioningEnabled:    options.ProvisioningEnabled,
		operationsEnabled:      options.OperationsEnabled,
		provisioningAllowed:    options.ProvisioningAllowed,
		now:                    options.Now,
		newID:                  options.NewID,
		newLeaseToken:          options.NewLeaseToken,
		admit:                  options.Admit,
		admitRestore:           options.AdmitRestore,
		admitResize:            options.AdmitResize,
		autoGrowAllowance:      options.AutoGrowAllowance,
		maxDatabasesPerAccount: options.MaxDatabasesPerAccount,
		maxBranchesPerAccount:  options.MaxBranchesPerAccount,
		freePlan:               options.FreePlan,

		admitScheduledRestoreDrill: options.AdmitScheduledRestoreDrill,
	}, nil
}

func (s *Service) reservationLimit(ctx context.Context, accountID string) (int, error) {
	limit, err := s.maxDatabasesPerAccount(ctx, PolicySubject(ctx, accountID))
	if err != nil {
		return 0, err
	}
	if limit < 1 || limit > 100 {
		return 0, ErrInvalid
	}
	return limit, nil
}

// DatabaseLimit is the number of databases the account may hold, counting
// ones still provisioning, restoring or deleting.
func (s *Service) DatabaseLimit(ctx context.Context, accountID string) (int, error) {
	if accountID == "" {
		return 0, ErrInvalid
	}
	return s.reservationLimit(ctx, accountID)
}

func (s *Service) Create(ctx context.Context, request CreateRequest) (Database, error) {
	return s.create(ctx, request, "", Backend{})
}

// CreateWithID is for durable workflows which reserve a resource identity
// before asking the provider to create it. A name collision must not adopt a
// different database, even if its configuration happens to match.
func (s *Service) CreateWithID(ctx context.Context, request CreateRequest, id string) (Database, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Database{}, ErrInvalid
	}
	return s.create(ctx, request, id, Backend{})
}

func (s *Service) create(ctx context.Context, request CreateRequest, reservedID string, backend Backend) (Database, error) {
	if !s.provisioningEnabled() {
		return Database{}, ErrProvisioningClosed
	}
	if request.AccountID == "" {
		return Database{}, ErrInvalid
	}
	if !ValidName(request.Name) {
		return Database{}, errInvalidName
	}
	rehearsal := backend.ID != "" && request.Name == migrationRehearsalDatabaseName(reservedID)
	if err := request.Spec.Validate(); err != nil {
		return Database{}, err
	}
	if !s.provisioningAllowed(ctx, request.AccountID) {
		return Database{}, ErrProvisioningClosed
	}
	existing, err := s.store.FindByName(ctx, request.AccountID, request.Name)
	if err == nil {
		if existing.Restorable(s.now()) {
			return Database{}, fmt.Errorf("%w: the name %q belongs to a database scheduled for deletion; undelete it, or delete it with purge=true to reuse the name now", ErrConflict, request.Name)
		}
		if reservedID != "" && existing.ID != reservedID || !existing.Preview.IsZero() {
			return Database{}, ErrConflict
		}
		if !rehearsal {
			if _, err := s.Get(ctx, existing.AccountID, existing.ID); err != nil {
				return Database{}, err
			}
		}
		if existing.Spec != request.Spec || rehearsal && (existing.BackendID != backend.ID || existing.BackendFingerprint != backend.Fingerprint) {
			return Database{}, fmt.Errorf("%w: a database named %q already exists with a different configuration", ErrConflict, request.Name)
		}
		if existing.State == StateReady {
			return existing, nil
		}
		return s.Reconcile(ctx, existing.AccountID, existing.ID)
	}
	if !errors.Is(err, ErrNotFound) {
		return Database{}, err
	}
	// Resolve placement before admission: a region with no backend or an
	// unsupported major is a request error, and must not surface as an
	// account-wide usage rejection (production-us hunt #9, H9-P101).
	if backend.ID == "" {
		backend, err = s.registry.Default(request.Spec.Region)
		if err != nil {
			return Database{}, err
		}
	}
	if err := backend.Capabilities.SupportsNewDatabase(request.Spec); err != nil {
		return Database{}, err
	}
	if s.admit != nil {
		if err := s.admit(ctx, PolicySubject(ctx, request.AccountID)); err != nil {
			return Database{}, err
		}
	}
	if err := s.admitFleet(ctx, PolicySubject(ctx, request.AccountID), true); err != nil {
		return Database{}, err
	}
	now := s.now()
	reservationLimit, err := s.reservationLimit(ctx, request.AccountID)
	if err != nil {
		return Database{}, err
	}
	databaseID := reservedID
	if databaseID == "" {
		databaseID = s.newID()
	}
	database, _, err := s.store.Reserve(ctx, Database{
		ID:                 databaseID,
		AccountID:          request.AccountID,
		OrgID:              Organization(ctx),
		Name:               request.Name,
		Spec:               request.Spec,
		BackendID:          backend.ID,
		BackendFingerprint: backend.Fingerprint,
		State:              StateProvisioning,
		DesiredGeneration:  1,
		CreatedAt:          now,
		UpdatedAt:          now,
	}, reservationLimit)
	if err != nil {
		return Database{}, quotaDetail(err, reservationLimit)
	}
	if database.IsMaskedBranch() || database.Spec != request.Spec || database.Name != request.Name || reservedID != "" && database.ID != reservedID {
		return Database{}, ErrConflict
	}
	if database.State == StateReady {
		return database, nil
	}
	return s.Reconcile(ctx, database.AccountID, database.ID)
}

// Restore creates a new database from a ready source without changing the
// source or any existing bindings. The target row stores the source provider
// identity and timestamp before provider I/O, so a worker crash can safely
// resume the same restore intent.
func (s *Service) Restore(ctx context.Context, request RestoreDatabaseRequest) (Database, error) {
	database, _, err := s.RestoreWithResult(ctx, request)
	return database, err
}

// RestoreWithResult also reports whether this invocation reserved the target.
// Callers must compensate only resources they created, never adopted restores.
// Its error comes with a zero Database except ErrConflict for a copy still
// being made (restoreInProgress): another worker holds it, or the provider
// accepted it and it waits for its next check. That row is provisioning and
// need not be leased.
func (s *Service) RestoreWithResult(ctx context.Context, request RestoreDatabaseRequest) (Database, bool, error) {
	return s.restoreWithResult(ctx, request, nil)
}

// prepareRestore resolves the same restore intent for a dry run and a write.
// Only restoreWithResult may reserve a row, reconcile a copy or start provider work.
func (s *Service) prepareRestore(ctx context.Context, request RestoreDatabaseRequest, drill *restoreDrillRun) (restorePlan, error) {
	// A restore copies a database that exists, so it is recovery, not a new
	// database: the operations gate decides (ADR-20261103091657).
	if !s.operationsEnabled() {
		return restorePlan{}, ErrProvisioningClosed
	}
	regional := request.RecoveryRegion != ""
	if regional && (request.TTL != 0 || request.SourceDefinition != nil) {
		return restorePlan{}, ErrInvalid
	}
	if request.Latest {
		if !request.PointInTime.IsZero() {
			return restorePlan{}, ErrInvalid
		}
		if !regional {
			request.PointInTime = s.now().Add(-LatestRestoreLag)
		}
	}
	// The catalog stores the point with microsecond precision. A finer
	// point (an RFC 3339 time with seven or more fractional digits) read back
	// as a different instant, so the reservation compared unequal to its own
	// request and the restore answered managed_postgres_conflict (production
	// journey 2026-11-18: 13:52:38.3528715Z).
	request.PointInTime = request.PointInTime.UTC().Truncate(time.Microsecond)
	if request.AccountID == "" || request.SourceDatabaseID == "" || !ValidName(request.Name) || request.PointInTime.IsZero() && (!regional || !request.Latest) || !validBranchTTL(request.TTL) ||
		request.WithinLimit && request.TTL > 0 {
		return restorePlan{}, ErrInvalid
	}
	if !s.provisioningAllowed(ctx, request.AccountID) {
		return restorePlan{}, ErrProvisioningClosed
	}
	source, err := s.Get(ctx, request.AccountID, request.SourceDatabaseID)
	if err != nil {
		return restorePlan{}, err
	}
	if drill != nil && !drill.matchesSource(source) {
		return restorePlan{}, errRestoreDrillSourceChanged
	}
	if !source.Preview.IsZero() {
		return restorePlan{}, ErrPreviewDatabase
	}
	now := s.now()
	currentRestoreWindow := source.Spec.RestoreWindowSeconds
	if request.SourceDefinition != nil {
		definition := *request.SourceDefinition
		if definition.Spec.Validate() != nil || definition.Spec.RestoreWindowSeconds <= 0 || definition.BackendID == "" || definition.BackendFingerprint == "" || definition.ProviderResourceID == "" || definition.DataResourceID != "" && !validDataResourceID(definition.DataResourceID) {
			return restorePlan{}, ErrInvalid
		}
		if source.BackendID != definition.BackendID || source.BackendFingerprint != definition.BackendFingerprint || source.ProviderResourceID != definition.ProviderResourceID || source.DataResourceID != definition.DataResourceID {
			return restorePlan{}, ErrConflict
		}
		source.Spec = definition.Spec
	}
	// Returning an existing restore does not require its original point to
	// remain in retention: the durable target has already been reserved.
	existing, err := s.store.FindByName(ctx, request.AccountID, request.Name)
	if err == nil {
		if drill != nil {
			if !drill.ownsCopy(existing) {
				return restorePlan{}, errRestoreDrillCopyConflict
			}
		} else if _, err := s.Get(ctx, existing.AccountID, existing.ID); err != nil {
			return restorePlan{}, err
		}
		if err := validateRestoreCopy(existing, source, request); err != nil {
			if err == ErrConflict { //nolint:errorlint // only the bare sentinel lacks a reason
				err = fmt.Errorf("%w: a database or branch named %q already exists and is not this copy; choose another name", ErrConflict, request.Name)
			}
			return restorePlan{}, err
		}
		return restorePlan{request: request, source: source, existing: &existing}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return restorePlan{}, err
	}
	// Readiness admits a new restore. An already reserved target owns its
	// recovery intent even if the source is now updating or being deleted.
	if source.State != StateReady || source.ProviderResourceID == "" {
		return restorePlan{source: source}, fmt.Errorf("%w: the source database is %s; retry when it is ready", ErrConflict, source.State)
	}
	target := source
	if regional {
		target, request.PointInTime, err = s.prepareRegionalRestore(ctx, source, request, now)
		if err != nil {
			return restorePlan{}, err
		}
	}
	if !request.PointInTime.Before(now) || currentRestoreWindow <= 0 || source.Spec.RestoreWindowSeconds <= 0 ||
		now.Sub(request.PointInTime) > time.Duration(currentRestoreWindow)*time.Second ||
		now.Sub(request.PointInTime) > time.Duration(source.Spec.RestoreWindowSeconds)*time.Second {
		return restorePlan{}, fmt.Errorf("%w: point in time must be in the past and within the source's %s restore window", ErrInvalid, time.Duration(min(currentRestoreWindow, source.Spec.RestoreWindowSeconds))*time.Second)
	}
	// While the subject's restore history is limited (ADR-20261123062111 D2)
	// the provider keeps only the limited window. Refuse an older point here,
	// before a target is reserved, and say why.
	var observation switchRestoreObservation
	if request.WithinLimit {
		observation = s.observeSwitchRestore(ctx, source, request.PointInTime, now)
		if observation.blocked {
			return restorePlan{observation: observation}, ErrInvalid
		}
	} else if limited := s.historyLimitedRestoreWindow(ctx, source); limited > 0 && now.Sub(request.PointInTime) > time.Duration(limited)*time.Second {
		return restorePlan{}, fmt.Errorf("%w: point in time is outside the source's %s restore window: restore history this month passed twice the plan's included history with overage off, so older history was dropped; "+
			"turn overage on (gregale postgres overage set on) to keep the full window again from the next sweep", ErrInvalid, time.Duration(limited)*time.Second)
	}
	// No database has history from before it existed. The provider rejects
	// such a point only after the target is reserved, leaving a failed row
	// on the account's database quota (production-us hunt #9).
	if request.PointInTime.Before(source.CreatedAt) {
		if request.Latest {
			return restorePlan{}, fmt.Errorf("%w: the source database was created less than %s ago; retry in a few seconds", ErrInvalid, LatestRestoreLag)
		}
		return restorePlan{}, fmt.Errorf("%w: point in time is before the source database was created (%s)", ErrInvalid, source.CreatedAt.UTC().Format(time.RFC3339))
	}
	// A major upgrade preserves the older major's recovery archive. Persist
	// that historical major before any target or quota slot is reserved.
	if !regional {
		target.RestoreRecoveryTimeline = 0
		target.Spec, err = s.resolveRestoreSpec(ctx, source, request.PointInTime, request.SourceDefinition != nil)
		if err != nil {
			return restorePlan{}, err
		}
		source.Spec = target.Spec
	}
	admit := s.admit
	if s.admitRestore != nil && drill == nil && request.SourceDefinition == nil && request.TTL == 0 {
		admit = s.admitRestore
	}
	reservationLimit, err := s.admitRestoreReservation(ctx, request.AccountID, admit, RestoreSourceDefinition{
		Spec: target.Spec, BackendID: target.BackendID, BackendFingerprint: target.BackendFingerprint, ProviderResourceID: source.ProviderResourceID, DataResourceID: source.DataResourceID})
	if err != nil {
		return restorePlan{}, err
	}
	return restorePlan{request: request, source: source, target: target, now: now, reservationLimit: reservationLimit, observation: observation}, nil
}

// Check the name lookup and the actual reservation identically. Another
// restore may take the name between the two operations.
func validateRestoreCopy(database, source Database, request RestoreDatabaseRequest) error {
	regional := request.RecoveryRegion != ""
	if database.IsMaskedBranch() || database.RestoreSourceDatabaseID != request.SourceDatabaseID || !request.Latest && !database.RestorePointInTime.Equal(request.PointInTime.UTC()) ||
		!branchExpiryMatches(database, request.TTL) || database.RestoreFromRecovery != regional ||
		regional && database.Spec.Region != request.RecoveryRegion {
		return ErrConflict
	}
	if request.SourceDefinition != nil && !restoreMatchesSourceDefinition(database, source) {
		return ErrConflict
	}
	if request.WithinLimit && !database.RestoreSlotUntil.IsZero() {
		return ErrQuotaExceeded
	}
	if request.WithinLimit && database.RestoreSourceResourceID != databaseDataResource(source) {
		return ErrConflict
	}
	return nil
}

func (s *Service) restoreWithResult(ctx context.Context, request RestoreDatabaseRequest, drill *restoreDrillRun) (Database, bool, error) {
	plan, err := s.prepareRestore(ctx, request, drill)
	if err != nil {
		return Database{}, false, err
	}
	if existing := plan.existing; existing != nil {
		if existing.State == StateReady {
			return *existing, false, nil
		}
		database, err := s.Reconcile(ctx, existing.AccountID, existing.ID)
		if errors.Is(err, ErrConflict) && database.ID == "" {
			database = s.restoreInProgress(ctx, *existing)
		}
		return database, false, err
	}
	request = plan.request
	regional := request.RecoveryRegion != ""
	source, target := plan.source, plan.target
	now, reservationLimit := plan.now, plan.reservationLimit
	if request.WithinLimit {
		ctx = reserveWithinLimit(ctx)
	}
	var expiresAt time.Time
	if request.TTL > 0 {
		expiresAt = now.Add(request.TTL)
	}
	if inBranchAllowanceTTL(request.TTL) {
		// A short-lived branch takes a place in the branch allowance, not
		// the database limit (ADR-20261106103654 amendment 1).
		if reservationLimit, err = s.branchAllowance(ctx, request.AccountID); err != nil {
			return Database{}, false, err
		}
		ctx = reserveAsBranch(ctx, reservationLimit)
	}
	var targetID string
	if drill != nil {
		targetID = drill.targetID
	} else {
		targetID = s.newID()
	}
	database, created, err := s.store.Reserve(ctx, Database{
		ID:                      targetID,
		AccountID:               request.AccountID,
		OrgID:                   source.OrgID,
		Name:                    request.Name,
		Spec:                    target.Spec,
		BackendID:               target.BackendID,
		BackendFingerprint:      target.BackendFingerprint,
		RestoreFromRecovery:     regional,
		RestoreRecoveryTimeline: target.RestoreRecoveryTimeline,
		RestoreSourceDatabaseID: source.ID,
		RestoreSourceResourceID: databaseDataResource(source),
		RestorePointInTime:      request.PointInTime.UTC(),
		ExpiresAt:               expiresAt,
		State:                   StateProvisioning,
		DesiredGeneration:       1,
		CreatedAt:               now,
		UpdatedAt:               now,
	}, reservationLimit)
	if err != nil {
		return Database{}, false, quotaDetail(err, reservationLimit)
	}
	if drill != nil && !drill.ownsCopy(database) {
		return Database{}, false, errRestoreDrillCopyConflict
	}
	if err := validateRestoreCopy(database, source, request); err != nil {
		return Database{}, false, err
	}
	if database.State == StateReady {
		return database, created, nil
	}
	ready, err := s.Reconcile(ctx, database.AccountID, database.ID)
	if err != nil {
		return database, created, err
	}
	return ready, created, nil
}

// AdmitRestoreReservation validates operator rollout, account admission,
// provider capabilities and entitlements without provider IO. Internal clone
// writers must separately authenticate their capture and atomically reserve
// the target with its owner and live source lineage. This grants no access to
// an existing private database.
func (s *Service) AdmitRestoreReservation(ctx context.Context, accountID string, definition RestoreSourceDefinition) (int, error) {
	return s.admitRestoreReservation(ctx, accountID, s.admit, definition)
}

func (s *Service) admitRestoreReservation(ctx context.Context, accountID string, admit func(context.Context, string) error, definition RestoreSourceDefinition) (int, error) {
	if !s.operationsEnabled() || !s.provisioningAllowed(ctx, accountID) {
		return 0, ErrProvisioningClosed
	}
	if accountID == "" || definition.Spec.Validate() != nil || definition.Spec.RestoreWindowSeconds <= 0 || definition.ProviderResourceID == "" ||
		definition.DataResourceID != "" && !validDataResourceID(definition.DataResourceID) {
		return 0, ErrInvalid
	}
	if admit != nil {
		if err := admit(ctx, PolicySubject(ctx, accountID)); err != nil {
			return 0, err
		}
	}
	if err := s.admitFleet(ctx, PolicySubject(ctx, accountID), true); err != nil {
		return 0, err
	}
	backend, err := s.registry.Resolve(definition.BackendID, definition.BackendFingerprint)
	if err != nil {
		return 0, err
	}
	if !backend.Capabilities.PointInTimeRestore || s.registry.UsagePolicy().Enabled && !backend.Capabilities.RestoreUsageIsolated && !backend.Capabilities.RestoreUsageIncludedInSource {
		return 0, ErrUnsupported
	}
	if err := backend.Capabilities.Supports(definition.Spec); err != nil {
		return 0, err
	}
	return s.reservationLimit(ctx, accountID)
}

// historyLimitedRestoreWindow is the limited restore window the source's
// provider object keeps, or zero (HistoryLimitedRestoreWindow).
func (s *Service) historyLimitedRestoreWindow(ctx context.Context, source Database) int64 {
	backend, err := s.registry.Resolve(source.BackendID, source.BackendFingerprint)
	if err != nil {
		return 0
	}
	return HistoryLimitedRestoreWindow(ctx, backend.Provider, source)
}

func restoreMatchesSourceDefinition(target, source Database) bool {
	return target.ID != source.ID && target.Spec == source.Spec && target.BackendID == source.BackendID && target.BackendFingerprint == source.BackendFingerprint &&
		target.RestoreSourceResourceID == databaseDataResource(source) && target.State != StateDeleting && target.State != StateDeleted &&
		(target.ProviderResourceID == "" || target.ProviderResourceID != source.ProviderResourceID && target.ProviderResourceID != databaseDataResource(source))
}

// restoreInProgress is a restore's copy still being made: another worker holds
// its lease right now, or the provider accepted it and it waits for its next
// check (released with no error code). Restore answers its conflict with that
// row so a caller can tell a copy in progress from a failed one (an
// environment branch waits instead of backing off; prod 2026-11-27 and
// 2026-11-28, backoffs held a branch's data for 24 s). Any other conflict (a
// failed, deleting or backed-off copy) keeps the empty row.
func (s *Service) restoreInProgress(ctx context.Context, existing Database) Database {
	current, err := s.store.Get(ctx, existing.AccountID, existing.ID)
	now := s.now()
	if err != nil || current.State != StateProvisioning {
		return Database{}
	}
	leased := current.LeaseToken != "" && current.LeaseUntil.After(now) && !current.RetryAt.After(now)
	polling := current.ProviderResourceID != "" && current.LastErrorCode == "" && current.RetryAt.After(now)
	if !leased && !polling {
		return Database{}
	}
	return current
}

// A restore the provider accepted but has not finished is checked again
// every restorePendingQuickPoll for its first 10 s and every 2 s up to
// restorePendingQuickWindow: a point-in-time branch is usually ready within
// seconds, and the poll interval kept a copy that was ready waiting 15 s for
// its next check (prod 2026-11-28: an environment branch's data took 22 s, 16
// of them waiting). A check is a few provider API reads (no database
// connection), about 20 per restore in that window.
const (
	restorePendingQuickPoll   = time.Second
	restorePendingQuickWindow = 30 * time.Second
)

// pendingPollDelay is when a database the provider is still making is
// checked again.
func pendingPollDelay(database Database, now time.Time, poll time.Duration) time.Duration {
	age := now.Sub(database.CreatedAt)
	switch {
	case database.RestoreSourceResourceID == "" || age >= restorePendingQuickWindow:
		return poll
	case age < 10*time.Second:
		return min(poll, restorePendingQuickPoll)
	default:
		return min(poll, 2*restorePendingQuickPoll)
	}
}

func (s *Service) Reconcile(ctx context.Context, accountID, databaseID string) (Database, error) {
	database, err := s.store.Get(ctx, accountID, databaseID)
	if err != nil {
		return Database{}, err
	}
	switch database.State {
	case StateUpdating:
		return s.reconcileResize(ctx, database)
	case StateReady:
		if database.EnvironmentCloneOperationID != "" {
			proofs, ok := s.store.(CloneRestoreProofStore)
			if !ok {
				return Database{}, ErrUnsupported
			}
			proof, err := proofs.GetCloneRestoreProof(ctx, accountID, databaseID)
			if err != nil {
				return Database{}, err
			}
			if err := validateCloneRestoreProof(database, proof); err != nil {
				return Database{}, err
			}
		}
		return database, nil
	case StateDeleting, StateDeleted:
		return Database{}, ErrConflict
	case StateProvisioning, StateFailed:
		// Admission already reserved it; a lapsed approval must not strand it.
		if !s.operationsEnabled() || !s.provisioningAllowed(ctx, accountID) {
			return Database{}, ErrUnavailable
		}
	default:
		return Database{}, ErrConflict
	}
	if database.EnvironmentCloneOperationID != "" {
		if _, ok := s.store.(CloneRestoreProofStore); !ok {
			return Database{}, ErrUnsupported
		}
	}
	now := s.now()
	leaseToken := s.newLeaseToken()
	leaseDuration, providerTimeout := s.leaseDuration, s.providerTimeout
	if database.IsMaskedBranch() {
		leaseDuration = max(leaseDuration, 3*time.Minute)
		providerTimeout = 100 * time.Second
	}
	database, err = s.store.Claim(ctx, accountID, databaseID, leaseToken, StateProvisioning, now, now.Add(leaseDuration))
	if err != nil {
		return Database{}, err
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Database{}, s.releaseKnownError(ctx, database, StateFailed, "backend_unavailable", ErrUnavailable, time.Hour)
	}
	if err := backend.Capabilities.Supports(database.Spec); err != nil {
		return Database{}, s.releaseKnownError(ctx, database, StateFailed, "unsupported", err, time.Hour)
	}
	timedContext, stageTimes := WithStageTimes(ctx)
	providerContext, cancel := context.WithTimeout(timedContext, providerTimeout)
	defer cancel()
	var observed ObservedDatabase
	if database.RestoreSourceResourceID != "" {
		defer logRestorePass(ctx, &database, &observed, time.Now(), stageTimes)
	}
	// hadVerification: the provider was handed a recorded verification, so
	// any verification it returns is a confirmation, not a new proof.
	hadVerification := false
	if database.ProviderResourceID == "" {
		beginAccounting := func(ctx context.Context) error {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
			defer cancel()
			if err := s.store.BeginAccounting(writeCtx, database.ID, leaseToken, s.now()); err != nil {
				return err
			}
			database.AccountingRequired = true
			return ctx.Err()
		}
		// A restore through a provider that defers accounting commits the
		// obligation itself, just before it can create or adopt the target
		// (ADR-581 amendment 2026-12-17). Every other path commits it here,
		// before the first provider call.
		_, deferred := backend.Provider.(DeferredRestoreAccounting)
		deferred = deferred && database.RestoreSourceResourceID != "" && !database.AccountingRequired
		if !deferred {
			if err := beginAccounting(providerContext); err != nil {
				return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, err)
			}
		} else if err := providerContext.Err(); err != nil {
			return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, err)
		}
		if database.RestoreSourceResourceID != "" {
			request := RestoreRequest{ResourceID: database.ID, SourceResourceID: database.RestoreSourceResourceID,
				Spec: database.Spec, PointInTime: database.RestorePointInTime, IdempotencyKey: "restore-" + database.ID,
				FromRecoveryArchive: database.RestoreFromRecovery, RecoveryTimeline: database.RestoreRecoveryTimeline}
			restoreStarted := time.Now()
			if receipts, ok := backend.Provider.(RestoreCreationProvider); ok {
				hook := AccountingHook(nil)
				if deferred {
					hook = beginAccounting
				}
				observed, err = s.reconcileRestoreCreation(providerContext, receipts, database, request, hook)
			} else {
				observed, err = backend.Provider.Restore(providerContext, request)
			}
			TimeStage(providerContext, "provider_restore", restoreStarted)
		} else {
			observed, err = backend.Provider.Provision(providerContext, ProvisionRequest{
				ResourceID:     database.ID,
				Spec:           database.Spec,
				IdempotencyKey: "provision-" + database.ID,
			})
		}
	} else {
		if inspector, ok := backend.Provider.(RestoreInspector); ok && database.RestoreSourceResourceID != "" {
			recorded, recordedErr := s.restoreVerification(ctx, database)
			if recordedErr != nil {
				return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, recordedErr)
			}
			hadVerification = recorded != nil
			inspectStarted := time.Now()
			observed, err = inspector.InspectRestore(providerContext, database.ProviderResourceID, RestoreRequest{
				ResourceID: database.ID, SourceResourceID: database.RestoreSourceResourceID,
				Spec: database.Spec, PointInTime: database.RestorePointInTime, IdempotencyKey: "restore-" + database.ID,
				Verification: recorded,
			})
			TimeStage(providerContext, "provider_inspect", inspectStarted)
		} else if inspector, ok := backend.Provider.(ProvisionInspector); ok && database.RestoreSourceResourceID == "" {
			observed, err = inspector.InspectProvision(providerContext, database.ProviderResourceID)
		} else {
			observed, err = backend.Provider.Inspect(providerContext, database.ProviderResourceID)
		}
		if errors.Is(err, ErrNotFound) {
			// The Gregale resource still exists; an upstream disappearance is
			// an availability incident, not a customer-facing 404.
			err = ErrUnavailable
		}
		if err == nil && observed.ProviderResourceID != database.ProviderResourceID {
			err = ErrUnavailable
		}
	}
	if errors.Is(err, ErrRestoreSourceHeld) {
		return Database{}, s.releaseKnownError(ctx, database, StateFailed, "restore_source_held", withLoggableReason(normalizeProviderError(err), err), time.Hour)
	}
	if err != nil {
		return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, err)
	}
	observed.Spec = SpecForObservation(database.Spec, observed.Spec)
	if err := validateCloneRestoreObservation(database, observed); err != nil {
		code := "restore_lineage_unavailable"
		if errors.Is(err, ErrConflict) {
			code = "restore_lineage_mismatch"
		}
		return Database{}, s.releaseKnownError(ctx, database, StateProvisioning, code, err, retryDelay(err, database.AttemptCount))
	}
	if database.ProviderResourceID == "" {
		if observed.ProviderResourceID == "" {
			return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, ErrUnavailable)
		}
		if err := s.recordProviderResource(ctx, database.ID, leaseToken, observed.ProviderResourceID); err != nil {
			return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, err)
		}
		database.ProviderResourceID = observed.ProviderResourceID
	}
	recordStarted := time.Now()
	if err := s.recordRestoreVerification(ctx, database, observed); err != nil {
		return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, err)
	}
	TimeStage(providerContext, "record_verification", recordStarted)
	if !hadVerification {
		confirmStarted := time.Now()
		observed = s.confirmNewRestoreVerification(providerContext, backend, database, observed)
		TimeStage(providerContext, "confirm_verification", confirmStarted)
	}
	switch observed.Status {
	case ProviderStatusPending:
		if err := s.release(ctx, database.ID, leaseToken, StateProvisioning, "", pendingPollDelay(database, now, s.pollInterval)); err != nil {
			return Database{}, err
		}
		return s.store.Get(ctx, accountID, databaseID)
	case ProviderStatusDeleting:
		// The provider is removing what it made: not progress, so it keeps
		// a code (no quick poll, not a copy in progress) and its attempts.
		if err := s.release(ctx, database.ID, leaseToken, StateProvisioning, "provider_deleting", s.pollInterval); err != nil {
			return Database{}, err
		}
		return s.store.Get(ctx, accountID, databaseID)
	case ProviderStatusReady:
		if observed.Spec != database.Spec {
			return Database{}, s.releaseKnownError(ctx, database, StateFailed, "spec_mismatch", ErrConflict, time.Hour)
		}
		if database.IsMaskedBranch() {
			if err := s.validateMaskedBranchCopy(providerContext, database, observed, backend); err != nil {
				return Database{}, s.releaseMaskedBranchError(ctx, database, err)
			}
		}
		if database.EnvironmentCloneOperationID != "" {
			finishContext, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
			defer finishCancel()
			result, finishErr := s.store.(CloneRestoreProofStore).FinishCloneRestoreProvision(finishContext, database, observed, s.now())
			if finishErr != nil {
				return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, finishErr)
			}
			return result, nil
		}
		if observed.DataResourceID != "" {
			pins, ok := s.store.(DataResourceProvisionStore)
			if !ok {
				return Database{}, s.releaseKnownError(ctx, database, StateProvisioning, "data_identity_unavailable", ErrUnsupported, time.Hour)
			}
			finishContext, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
			defer finishCancel()
			result, finishErr := pins.FinishProvisionWithDataResource(finishContext, database, observed, s.now())
			if finishErr != nil {
				return Database{}, s.releaseProviderError(ctx, database, StateProvisioning, finishErr)
			}
			return result, nil
		}
		return s.finishProvision(ctx, database.ID, leaseToken)
	case ProviderStatusFailed:
		return Database{}, s.releaseKnownError(ctx, database, StateFailed, "provider_failed", ErrUnavailable, time.Hour)
	default:
		return Database{}, s.releaseProviderError(ctx, database, StateFailed, ErrUnavailable)
	}
}

// Clone-owned reservations must prove their physical origin before adopting a
// provider identity, and again when asynchronous provisioning becomes ready.
// The publication gate separately requires durable, coordinated data evidence.
func validateCloneRestoreObservation(database Database, observed ObservedDatabase) error {
	if database.RestoreSourceResourceID == "" && database.EnvironmentCloneOperationID == "" {
		return nil
	}
	// Every restore keeps its source and point pinned while asynchronously
	// becoming ready. Successful creation is not permanent data correctness.
	if observed.RestoreLineage == nil || observed.RestoreLineage.SourceResourceID == "" || observed.RestoreLineage.PointInTime.IsZero() || observed.ProviderResourceID == "" {
		return ErrUnavailable
	}
	if observed.ProviderResourceID == database.RestoreSourceResourceID || observed.RestoreLineage.SourceResourceID != database.RestoreSourceResourceID || !observed.RestoreLineage.PointInTime.Equal(database.RestorePointInTime) {
		return ErrConflict
	}
	if database.EnvironmentCloneOperationID == "" {
		return nil
	}
	if observed.RestoreLineage == nil || observed.RestoreLineage.SourceResourceID == "" || observed.RestoreLineage.PointInTime.IsZero() || observed.ProviderResourceID == "" || !validDataResourceID(observed.DataResourceID) {
		return ErrUnavailable
	}
	if database.RestoreSourceDatabaseID == "" || database.RestoreSourceResourceID == "" || database.RestorePointInTime.IsZero() ||
		observed.ProviderResourceID == database.RestoreSourceResourceID || observed.DataResourceID == database.RestoreSourceResourceID || database.DataResourceID != "" && database.DataResourceID != observed.DataResourceID ||
		observed.RestoreLineage.SourceResourceID != database.RestoreSourceResourceID ||
		!observed.RestoreLineage.PointInTime.Equal(database.RestorePointInTime) {
		return ErrConflict
	}
	return nil
}

func (s *Service) Delete(ctx context.Context, accountID, databaseID string) (Database, error) {
	database, err := s.Get(ctx, accountID, databaseID)
	if err != nil {
		return Database{}, err
	}
	return s.delete(ctx, database)
}

// DeleteEnvironmentCloneTarget deletes a database that a full environment
// clone restored for its target, when the clone will not publish
// (ADR-20261024224230). Customers cannot see such a database, so the clone's
// own operation names it.
func (s *Service) DeleteEnvironmentCloneTarget(ctx context.Context, accountID, databaseID, operationID string) (Database, error) {
	database, err := s.store.Get(ctx, accountID, databaseID)
	if err != nil {
		return Database{}, err
	}
	if operationID == "" || database.EnvironmentCloneOperationID != operationID {
		return Database{}, ErrConflict
	}
	return s.delete(ctx, database)
}

func (s *Service) delete(ctx context.Context, database Database) (Database, error) {
	accountID, databaseID := database.AccountID, database.ID
	if database.State == StateDeleted {
		return database, nil
	}
	now := s.now()
	leaseToken := s.newLeaseToken()
	database, err := s.store.ClaimDelete(ctx, accountID, databaseID, leaseToken, now, now.Add(s.leaseDuration))
	if err != nil {
		return Database{}, err
	}
	if kept, waiting, err := s.keepForRestoreCopies(ctx, database); waiting {
		return kept, err
	}
	if database.ProviderResourceID == "" && !database.AccountingRequired {
		// New reservations that never reached provider I/O have nothing to
		// destroy. Legacy reservations are conservatively backfilled instead.
		return s.finishDelete(ctx, database.ID, leaseToken)
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Database{}, s.releaseKnownError(ctx, database, StateDeleting, "backend_unavailable", ErrUnavailable, time.Hour)
	}
	providerContext, cancel := context.WithTimeout(ctx, s.providerTimeout)
	defer cancel()
	if database.ProviderResourceID == "" && database.RestoreSourceResourceID != "" {
		if receipts, ok := backend.Provider.(RestoreCreationProvider); ok {
			accepted, receiptErr := s.restoreCreation(providerContext, database)
			if receiptErr != nil {
				return Database{}, s.releaseProviderError(ctx, database, StateDeleting, receiptErr)
			}
			if accepted != nil {
				return s.deleteRestoreCreation(ctx, providerContext, receipts, database, *accepted)
			}
		}
	}
	if database.ProviderResourceID == "" {
		identity, discoverErr := discoverResource(providerContext, backend.Provider, database)
		if errors.Is(discoverErr, ErrNotFound) {
			// A timed-out creation may still appear later. Absence now does
			// not prove either final shutdown or zero historical consumption.
			discoverErr = ErrUnavailable
		}
		if discoverErr != nil {
			return Database{}, s.releaseProviderError(ctx, database, StateDeleting, discoverErr)
		}
		if err := s.recordProviderResource(ctx, database.ID, leaseToken, identity); err != nil {
			return Database{}, s.releaseProviderError(ctx, database, StateDeleting, err)
		}
		database.ProviderResourceID = identity
	}
	if err := providerContext.Err(); err != nil {
		return Database{}, s.releaseProviderError(ctx, database, StateDeleting, err)
	}
	result, err := backend.Provider.Delete(providerContext, DeleteRequest{
		ResourceID:              database.ID,
		ProviderResourceID:      database.ProviderResourceID,
		RestoreSourceResourceID: database.RestoreSourceResourceID,
		RestorePointInTime:      database.RestorePointInTime,
		IdempotencyKey:          "delete-" + database.ID,
	})
	if errors.Is(err, ErrNotFound) {
		result.Done = true
		err = nil
	}
	if err != nil {
		return Database{}, s.releaseProviderError(ctx, database, StateDeleting, err)
	}
	if !result.Done {
		if err := s.release(ctx, database.ID, leaseToken, StateDeleting, "", s.pollInterval); err != nil {
			return Database{}, err
		}
		return s.store.Get(ctx, accountID, databaseID)
	}
	return s.finishDelete(ctx, database.ID, leaseToken)
}

func (s *Service) Get(ctx context.Context, accountID, databaseID string) (Database, error) {
	database, err := customerDatabase(ctx, s.store, accountID, databaseID)
	if err != nil {
		return Database{}, err
	}
	rows, err := s.withHealth(ctx, accountID, []Database{database})
	if err != nil {
		return Database{}, err
	}
	return rows[0], nil
}

// LiveHub returns the livequeryd hub serving database's live queries
// (ADR-20261016151947), or "" when its backend runs none.
func (s *Service) LiveHub(database Database) (string, error) {
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return "", err
	}
	return backend.LiveHub(database.ID), nil
}

// FindByName locates an account-owned durable reservation. Clone workers use
// their operation-specific name to recover after a crash before checkpointing
// the target ID, including after a completed restore's PITR window has expired.
func (s *Service) FindByName(ctx context.Context, accountID, name string) (Database, error) {
	return s.store.FindByName(ctx, accountID, name)
}

func (s *Service) List(ctx context.Context, accountID string) ([]Database, error) {
	if accountID == "" {
		return nil, ErrInvalid
	}
	var items []Database
	var err error
	if customers, ok := s.store.(CustomerDatabaseStore); ok {
		items, err = customers.ListCustomerDatabases(ctx, accountID)
	} else {
		items, err = s.store.List(ctx, accountID)
	}
	if err != nil {
		return nil, err
	}
	visible := make([]Database, 0, len(items))
	for _, database := range items {
		if database.EnvironmentCloneOperationID == "" {
			visible = append(visible, database)
		}
	}
	return s.withHealth(ctx, accountID, visible)
}

func (s *Service) releaseProviderError(ctx context.Context, database Database, next State, providerErr error) error {
	normalized := normalizeProviderError(providerErr)
	code, delay := providerErrorCode(providerErr), retryDelay(normalized, database.AttemptCount)
	if errors.Is(providerErr, ErrLineageUnproven) {
		code, delay = "restore_lineage_unavailable", lineageRetryDelay(s.pollInterval, database.AttemptCount)
	}
	if errors.Is(providerErr, pgerrors.ErrInheritedLoginLocked) {
		code = inheritedLoginLockedCode
		if next == StateProvisioning && database.AttemptCount >= inheritedLoginLockedAttempts {
			// Another attempt gets the same answer: stop showing progress.
			next, delay = StateFailed, time.Hour
		}
	}
	return s.releaseKnownError(ctx, database, next, code, withLoggableReason(normalized, providerErr), delay)
}

const (
	inheritedLoginLockedCode     = "inherited_login_locked"
	inheritedLoginLockedAttempts = 3
)

func (s *Service) releaseKnownError(ctx context.Context, database Database, next State, code string, operationErr error, delay time.Duration) error {
	if err := s.release(ctx, database.ID, database.LeaseToken, next, code, delay); err != nil {
		return errors.Join(operationErr, fmt.Errorf("release managed postgres lease: %w", err))
	}
	return operationErr
}

func (s *Service) release(ctx context.Context, databaseID, leaseToken string, next State, code string, delay time.Duration) error {
	now := s.now()
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.store.Release(finishContext, databaseID, leaseToken, next, code, now, now.Add(delay))
}

func (s *Service) recordProviderResource(ctx context.Context, databaseID, leaseToken, providerResourceID string) error {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.store.RecordProviderResource(finishContext, databaseID, leaseToken, providerResourceID, s.now())
}

func (s *Service) finishProvision(ctx context.Context, databaseID, leaseToken string) (Database, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.store.FinishProvision(finishContext, databaseID, leaseToken, s.now())
}

func (s *Service) finishDelete(ctx context.Context, databaseID, leaseToken string) (Database, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.store.FinishDelete(finishContext, databaseID, leaseToken, s.now())
}

// lineagePollAttempts bounds how long an unproven restore lineage is retried
// at the poll interval before the ordinary backoff applies (ADR-1259). Each
// attempt opens a provider historical connection, so it is not unbounded.
const lineagePollAttempts = 20

func lineageRetryDelay(poll time.Duration, attempt int32) time.Duration {
	if attempt <= lineagePollAttempts {
		return poll
	}
	return retryDelay(ErrUnavailable, attempt-lineagePollAttempts)
}

func retryDelay(err error, attempt int32) time.Duration {
	if errors.Is(err, ErrInvalid) || errors.Is(err, ErrUnsupported) || errors.Is(err, ErrQuotaExceeded) {
		return time.Hour
	}
	delay := 30 * time.Second
	for i := int32(1); i < attempt && delay < 15*time.Minute; i++ {
		delay *= 2
	}
	return min(delay, 15*time.Minute)
}

// quotaDetail names the database-count limit a reservation hit. The bare
// sentinel left "quota exceeded" without the limit or what counts toward it
// (production-us live test 2026-10-14; CLAUDE.md: limit errors carry the
// limit and the observed value).
func quotaDetail(err error, limit int) error {
	// The restore slot refusal names the copy to purge itself.
	if !errors.Is(err, ErrQuotaExceeded) || errors.Is(err, ErrRestoreSlotInUse) {
		return err
	}
	if errors.Is(err, ErrBranchLimit) {
		return fmt.Errorf("%w (%d of %d short-lived branches in use)", err, limit, limit)
	}
	return fmt.Errorf("%w: the account already has %d of %d databases (provisioning, restoring and still-deleting ones count; `gregale postgres list` shows each state); delete one or upgrade the plan", err, limit, limit)
}
