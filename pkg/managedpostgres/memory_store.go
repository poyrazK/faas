package managedpostgres

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
)

// MemoryStore is useful for unit tests and local wiring. Production adapters
// should enforce the same transitions transactionally in PostgreSQL.
type MemoryStore struct {
	switchRecoveries          map[string]switchRecovery
	resizes                   map[string]ResizeOperation
	cutovers                  map[string]Cutover
	fences                    map[string]CutoverAdmissionFence
	preflights                map[string]CutoverPreflight
	health                    map[string]memoryHealthEntry
	mu                        sync.Mutex
	billingSubjects           map[string]string
	databases                 map[string]Database
	names                     map[string]string
	bindings                  map[string]Binding
	rotationRefreshes         map[string]BindingRotationRefresh
	targets                   map[string]string
	usage                     map[usageKey]UsageRecord
	restoreProofs             map[string]RestoreProof
	creationReceipts          map[string]CreationReceipt
	restoreVerifications      map[string]memoryRestoreVerification
	usageProgress             map[usageProgressKey]UsageProgress
	usageImports              map[string]usageImportReceipt
	accountingReconciliations map[string]accountingReconciliationReceipt
	overage                   map[string]bool
	egressElected             map[string]bool
	capEvents                 map[memoryCapEventKey]CapEvent
	capEventsMailed           map[memoryCapEventKey]bool
	egressHolds               map[memoryEgressHoldKey]CapEvent
	historyLimits             map[memoryHistoryLimitKey]CapEvent
	restoreSlotNotices        map[memoryRestoreSlotNoticeKey]RestoreSlotNotice
	restoreSlotNoticesMailed  map[memoryRestoreSlotNoticeKey]bool
	planExcessNotices         map[string]memoryPlanExcessNotice
	overageDeliveries         map[memoryOverageKey]OverageDelivery
	overagePending            map[memoryOverageKey]OveragePendingStep
	usageWaivers              map[string][]usageWaiver
	// customRoles holds declared custom roles by database (ADR-20261116213000).
	customRoles map[string]map[string]CustomRole
	// localLogins holds developer-database local logins (ADR-20261203140817).
	localLogins map[string]LocalLogin
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		resizes:                   map[string]ResizeOperation{},
		cutovers:                  map[string]Cutover{},
		fences:                    map[string]CutoverAdmissionFence{},
		preflights:                map[string]CutoverPreflight{},
		health:                    map[string]memoryHealthEntry{},
		databases:                 map[string]Database{},
		billingSubjects:           map[string]string{},
		names:                     map[string]string{},
		bindings:                  map[string]Binding{},
		rotationRefreshes:         map[string]BindingRotationRefresh{},
		targets:                   map[string]string{},
		usage:                     map[usageKey]UsageRecord{},
		restoreProofs:             map[string]RestoreProof{},
		creationReceipts:          map[string]CreationReceipt{},
		restoreVerifications:      map[string]memoryRestoreVerification{},
		usageProgress:             map[usageProgressKey]UsageProgress{},
		usageImports:              map[string]usageImportReceipt{},
		accountingReconciliations: map[string]accountingReconciliationReceipt{},
		overage:                   map[string]bool{},
		egressElected:             map[string]bool{},
		capEvents:                 map[memoryCapEventKey]CapEvent{},
		capEventsMailed:           map[memoryCapEventKey]bool{},
		egressHolds:               map[memoryEgressHoldKey]CapEvent{},
		historyLimits:             map[memoryHistoryLimitKey]CapEvent{},
		restoreSlotNotices:        map[memoryRestoreSlotNoticeKey]RestoreSlotNotice{},
		restoreSlotNoticesMailed:  map[memoryRestoreSlotNoticeKey]bool{},
		planExcessNotices:         map[string]memoryPlanExcessNotice{},
		overageDeliveries:         map[memoryOverageKey]OverageDelivery{},
		overagePending:            map[memoryOverageKey]OveragePendingStep{},
		usageWaivers:              map[string][]usageWaiver{},
	}
}

func (s *MemoryStore) Reserve(ctx context.Context, database Database, limit int) (Database, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Database{}, false, intentErr
	}
	defer unlockIntent()
	if limit < 1 || limit > 100 {
		return Database{}, false, ErrInvalid
	}
	if database.EnvironmentCloneOperationID != "" || database.DataResourceID != "" || !database.Preview.IsZero() {
		return Database{}, false, ErrInvalid
	}
	key := databaseNameKey(database)
	if id, ok := s.names[key]; ok {
		if s.databases[id].EnvironmentCloneOperationID != "" || !s.databases[id].Preview.IsZero() {
			return Database{}, false, ErrConflict
		}
		if !restoreSlotAllowed(ctx) && !s.databases[id].RestoreSlotUntil.IsZero() {
			return Database{}, false, ErrQuotaExceeded
		}
		return cloneDatabase(s.databases[id]), false, nil
	}
	if database.ID == "" || database.AccountID == "" || !ValidName(database.Name) || database.State != StateProvisioning || database.BackendID == "" || database.BackendFingerprint == "" ||
		!validReservationExpiry(database) {
		return Database{}, false, ErrInvalid
	}
	if database.RetryAt.IsZero() {
		database.RetryAt = database.CreatedAt
	}
	if _, exists := s.databases[database.ID]; exists {
		return Database{}, false, ErrConflict
	}
	if database.RestoreSourceDatabaseID != "" {
		source, exists := s.databases[database.RestoreSourceDatabaseID]
		if !exists || source.AccountID != database.AccountID || source.EnvironmentCloneOperationID != "" {
			return Database{}, false, ErrNotFound
		}
		if database.RestoreFromRecovery && (source.RecoveryRegion != database.Spec.Region || source.Spec.Region == database.Spec.Region ||
			source.Spec.PostgresMajor < database.Spec.PostgresMajor || source.ObservedGeneration != source.DesiredGeneration) {
			return Database{}, false, ErrConflict
		}
		if source.State != StateReady || source.ProviderResourceID == "" ||
			databaseDataResource(source) != database.RestoreSourceResourceID {
			return Database{}, false, ErrConflict
		}
	}
	if database.InBranchAllowance() {
		// A short-lived branch takes a place in the branch allowance, never
		// the database limit or the restore slot (ADR-20261106103654
		// amendment 1).
		held := s.branchAllowanceUsedLocked(ctx, database)
		if allowance := branchLimit(ctx); allowance < 1 || held >= allowance {
			return Database{}, false, ErrBranchLimit
		}
		return s.insertReservationLocked(ctx, database), true, nil
	}
	active := 0
	for _, existing := range s.databases {
		// A PR preview environment's database and a short-lived branch are
		// outside the plan's limit (ADR-20261102123523, ADR-20261106103654).
		if s.sameQuotaOwner(ctx, existing, database) && existing.countsTowardDatabaseLimit() {
			active++
		}
	}
	if active >= limit {
		// Only a restore may go one database past the limit, while no other
		// database of the owner holds the slot (ADR-20261031123259), and
		// not one that must fit inside it.
		if database.RestoreSourceDatabaseID == "" || !restoreSlotAllowed(ctx) {
			return Database{}, false, ErrQuotaExceeded
		}
		for _, existing := range s.databases {
			if s.sameQuotaOwner(ctx, existing, database) && existing.State != StateDeleted && !existing.RestoreSlotUntil.IsZero() {
				return Database{}, false, ErrRestoreSlotInUse
			}
		}
		if active >= limit+api.ManagedPostgresRestoreSlots {
			return Database{}, false, ErrQuotaExceeded
		}
		database.RestoreSlotUntil = database.CreatedAt.Add(api.ManagedPostgresRestoreSlotWindow)
	}
	return s.insertReservationLocked(ctx, database), true, nil
}

// insertReservationLocked stores a new reservation; s.mu is held.
func (s *MemoryStore) insertReservationLocked(ctx context.Context, database Database) Database {
	s.databases[database.ID] = cloneDatabase(database)
	s.billingSubjects[database.ID] = PolicySubject(ctx, database.AccountID)
	s.names[databaseNameKey(database)] = database.ID
	s.inheritCustomRolesLocked(database)
	return cloneDatabase(database)
}

func (s *MemoryStore) FindByName(ctx context.Context, accountID, name string) (Database, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.names[accountID+"\x00"+name]
	if Organization(ctx) != "" {
		id, ok = s.names[Organization(ctx)+"\x00"+name]
		if !ok {
			for _, d := range s.databases {
				if d.Name == name && d.State != StateDeleted && inOwnershipScope(ctx, d, accountID) {
					id, ok = d.ID, true
					break
				}
			}
		}
	}
	if !ok {
		return Database{}, ErrNotFound
	}
	return cloneDatabase(s.databases[id]), nil
}

func (s *MemoryStore) Get(ctx context.Context, accountID, databaseID string) (Database, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	database, ok := s.databases[databaseID]
	if !ok || database.AccountID != accountID || !inOwnershipScope(ctx, database, accountID) {
		return Database{}, ErrNotFound
	}
	return cloneDatabase(database), nil
}

func (s *MemoryStore) readBranchAllowanceUsed(ctx context.Context, source Database) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int64(s.branchAllowanceUsedLocked(ctx, source)), nil
}

func (s *MemoryStore) branchAllowanceUsedLocked(ctx context.Context, owner Database) int {
	held := 0
	for _, existing := range s.databases {
		if s.sameQuotaOwner(ctx, existing, owner) && existing.CountsTowardLimit() && existing.InBranchAllowance() {
			held++
		}
	}
	return held
}

func (s *MemoryStore) List(ctx context.Context, accountID string) ([]Database, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Database, 0)
	for _, database := range s.databases {
		if ((Organization(ctx) != "" && inOwnershipScope(ctx, database, accountID)) || Organization(ctx) == "" && database.AccountID == accountID) && database.State != StateDeleted {
			items = append(items, cloneDatabase(database))
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreatedAt.Equal(items[j].CreatedAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].CreatedAt.Before(items[j].CreatedAt)
	})
	return items, nil
}

func (s *MemoryStore) Due(_ context.Context, includeProvisioning bool, limit int, now time.Time) ([]Database, error) {
	if limit < 1 || limit > 100 || now.IsZero() {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Database, 0)
	for _, database := range s.databases {
		provisioning := database.State == StateProvisioning || database.State == StateFailed
		if database.State != StateDeleting && database.State != StateUpdating && (!includeProvisioning || !provisioning) {
			continue
		}
		pendingHold := database.Restorable(now) && database.LastErrorCode == deletionHoldPendingCode &&
			!database.UpdatedAt.After(now.Add(-defaultPollInterval))
		if (database.RetryAt.After(now) && !pendingHold) || database.LeaseUntil.After(now) {
			continue
		}
		items = append(items, cloneDatabase(database))
	}
	dueAt := func(database Database) time.Time {
		if database.Restorable(now) && database.LastErrorCode == deletionHoldPendingCode {
			return database.UpdatedAt
		}
		return database.RetryAt
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := dueAt(items[i]), dueAt(items[j])
		if a.Equal(b) {
			return items[i].ID < items[j].ID
		}
		return a.Before(b)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (s *MemoryStore) Claim(ctx context.Context, accountID, databaseID, leaseToken string, operation State, now, leaseUntil time.Time) (Database, error) {
	if operation == StateDeleting {
		return s.ClaimDelete(ctx, accountID, databaseID, leaseToken, now, leaseUntil)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Database{}, intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok || database.AccountID != accountID {
		return Database{}, ErrNotFound
	}
	if leaseToken == "" || now.IsZero() || !leaseUntil.After(now) || (!database.LeaseUntil.IsZero() && database.LeaseUntil.After(now)) {
		return Database{}, ErrConflict
	}
	if operation != StateProvisioning && operation != StateUpdating {
		return Database{}, ErrInvalid
	}
	if (operation == StateProvisioning && database.State != StateProvisioning && database.State != StateFailed) || (operation == StateUpdating && database.State != StateUpdating) {
		return Database{}, ErrConflict
	}
	if database.RetryAt.After(now) {
		return Database{}, ErrConflict
	}
	if operation != database.State {
		database.LastErrorCode = ""
	}
	if database.AttemptCount < 30 {
		database.AttemptCount++
	}
	database.State = operation
	database.LeaseToken = leaseToken
	database.LeaseUntil = leaseUntil
	database.UpdatedAt = now
	database.RetryAt = now
	s.databases[databaseID] = database
	return cloneDatabase(database), nil
}

func (s *MemoryStore) ClaimDelete(ctx context.Context, accountID, databaseID, leaseToken string, now, leaseUntil time.Time) (Database, error) {
	if leaseToken == "" || now.IsZero() || !leaseUntil.After(now) {
		return Database{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Database{}, intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok || database.AccountID != accountID {
		return Database{}, ErrNotFound
	}
	if s.databaseCutoverPinned(databaseID) || database.State == StateUpdating || database.State == StateDeleted || (!database.LeaseUntil.IsZero() && database.LeaseUntil.After(now)) {
		return Database{}, ErrConflict
	}
	// Restore copies do not refuse a delete (ADR-20261103091657).
	for _, binding := range s.bindings {
		if binding.DatabaseID == database.ID && binding.State != BindingStateDeleted {
			return Database{}, errDatabaseHasBindings
		}
	}
	if database.State != StateDeleting {
		database.AttemptCount = 0
		database.LastErrorCode = ""
	}
	if database.AttemptCount < 30 {
		database.AttemptCount++
	}
	before := database
	database.State = StateDeleting
	// An immediate delete ends any scheduled window (ADR-20261029174950).
	database.PurgeAfter = time.Time{}
	database.LeaseToken = leaseToken
	database.LeaseUntil = leaseUntil
	database.UpdatedAt = now
	database.RetryAt = now
	s.databases[databaseID] = database
	s.trackUsageWaiverLocked(before, database)
	return cloneDatabase(database), nil
}

func (s *MemoryStore) BeginAccounting(ctx context.Context, databaseID, leaseToken string, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if databaseID == "" || leaseToken == "" || now.IsZero() {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok || database.State != StateProvisioning || database.LeaseToken != leaseToken || !database.LeaseUntil.After(now) {
		return ErrConflict
	}
	database.AccountingRequired = true
	database.UpdatedAt = now
	s.databases[databaseID] = database
	return nil
}

func (s *MemoryStore) RecordProviderResource(ctx context.Context, databaseID, leaseToken, providerResourceID string, now time.Time) error {
	if databaseID == "" || leaseToken == "" || providerResourceID == "" || now.IsZero() {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok {
		return ErrNotFound
	}
	if (database.State != StateProvisioning && database.State != StateDeleting) || database.LeaseToken != leaseToken || !database.LeaseUntil.After(now) {
		return ErrConflict
	}
	if database.ProviderResourceID != "" && database.ProviderResourceID != providerResourceID {
		return ErrConflict
	}
	database.ProviderResourceID = providerResourceID
	database.AccountingRequired = true
	database.UpdatedAt = now
	s.databases[databaseID] = database
	return nil
}

func (s *MemoryStore) FinishProvision(ctx context.Context, databaseID, leaseToken string, now time.Time) (Database, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Database{}, intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok {
		return Database{}, ErrNotFound
	}
	if database.State != StateProvisioning || database.LeaseToken != leaseToken || !database.LeaseUntil.After(now) || database.ProviderResourceID == "" {
		return Database{}, ErrConflict
	}
	database.State = StateReady
	database.ObservedGeneration = database.DesiredGeneration
	database.LastErrorCode = ""
	database.AttemptCount = 0
	database.RetryAt = now
	database.LeaseToken = ""
	database.LeaseUntil = time.Time{}
	database.UpdatedAt = now
	s.databases[databaseID] = database
	return cloneDatabase(database), nil
}

func (s *MemoryStore) Release(ctx context.Context, databaseID, leaseToken string, next State, errorCode string, now, retryAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok {
		return ErrNotFound
	}
	if database.LeaseToken != leaseToken || !database.LeaseUntil.After(now) {
		return ErrConflict
	}
	if (next != StateProvisioning && next != StateUpdating && next != StateDeleting && next != StateFailed) || !validErrorCode(errorCode) || now.IsZero() || retryAt.Before(now) {
		return ErrInvalid
	}
	database.State = next
	database.LastErrorCode = errorCode
	if errorCode == "" {
		// The provider still working is not a failed attempt (PostgresStore).
		database.AttemptCount = 0
	}
	database.LeaseToken = ""
	database.LeaseUntil = time.Time{}
	database.UpdatedAt = now
	database.RetryAt = retryAt
	s.databases[databaseID] = database
	return nil
}

func (s *MemoryStore) FinishDelete(ctx context.Context, databaseID, leaseToken string, now time.Time) (Database, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Database{}, intentErr
	}
	defer unlockIntent()
	database, ok := s.databases[databaseID]
	if !ok {
		return Database{}, ErrNotFound
	}
	if database.State != StateDeleting || database.LeaseToken != leaseToken || !database.LeaseUntil.After(now) {
		return Database{}, ErrConflict
	}
	for _, candidate := range s.databases {
		if candidate.RestoreSourceDatabaseID == database.ID && candidate.State != StateDeleted {
			return Database{}, ErrConflict
		}
	}
	for _, binding := range s.bindings {
		if binding.DatabaseID == database.ID && binding.State != BindingStateDeleted {
			return Database{}, ErrConflict
		}
	}
	database.State = StateDeleted
	database.LastErrorCode = ""
	database.AttemptCount = 0
	database.RetryAt = now
	database.LeaseToken = ""
	database.LeaseUntil = time.Time{}
	database.UpdatedAt = now
	database.DeletedAt = &now
	delete(s.names, databaseNameKey(database))
	s.databases[databaseID] = database
	return cloneDatabase(database), nil
}

func cloneDatabase(database Database) Database {
	if database.DeletedAt != nil {
		deletedAt := *database.DeletedAt
		database.DeletedAt = &deletedAt
	}
	return database
}
