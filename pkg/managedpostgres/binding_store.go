package managedpostgres

import (
	"context"
	"sort"
	"time"

	"github.com/onebox-faas/faas/pkg/db"
)

var _ BindingStore = (*MemoryStore)(nil)

func (s *MemoryStore) ReserveBinding(ctx context.Context, binding Binding) (Binding, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, false, intentErr
	}
	defer unlockIntent()
	if err := validateBindingReservation(binding); err != nil {
		return Binding{}, false, err
	}
	database, exists := s.databases[binding.DatabaseID]
	if !exists || database.AccountID != binding.DatabaseNamespace() || database.EnvironmentCloneOperationID != "" {
		return Binding{}, false, ErrNotFound
	}
	if isRestoreDrillDatabase(database) {
		copy := binding.rehearsalCopy
		if copy == nil || !copy.valid() || !copy.ownsBinding(binding) ||
			database.RestoreSourceDatabaseID != copy.SourceID || !database.RestorePointInTime.Equal(copy.PointInTime) {
			return Binding{}, false, ErrNotFound
		}
	}
	if database.State != StateReady && database.State != StateProvisioning {
		return Binding{}, false, ErrConflict
	}
	if binding.Access == CredentialReplicaOnly && database.Spec.Class != ClassProduction {
		return Binding{}, false, ErrUnsupported
	}
	if existing, ok := s.bindings[binding.ID]; ok {
		if !sameBindingReservation(existing, binding) {
			return Binding{}, false, ErrConflict
		}
		return cloneBinding(existing), false, nil
	}
	target := bindingTarget(binding.AppID, binding.Scope, binding.EnvironmentKey)
	if id, ok := s.targets[target]; ok {
		existing := s.bindings[id]
		if existing.DatabaseID != binding.DatabaseID || existing.Access != binding.Access {
			return Binding{}, false, ErrConflict
		}
		return cloneBinding(existing), false, nil
	}
	if s.databaseCutoverPinned(binding.DatabaseID) || s.reservedForOtherSwitch(binding.DatabaseID, "") {
		return Binding{}, false, ErrConflict
	}
	// Data API and Auth rely on row-level security (ADR-20261116213000).
	if (binding.Access == CredentialDataAPI || binding.Access == CredentialAuth) && s.hasBypassRLSRoleLocked(binding.DatabaseID) {
		return Binding{}, false, ErrBypassRLSConflict
	}
	if limit := binding.appBindingLimit; limit > 0 {
		count := 0
		for _, existing := range s.bindings {
			if existing.AppID == binding.AppID && existing.State != BindingStateDeleted {
				count++
			}
		}
		if count >= limit {
			return Binding{}, false, &BindingLimitError{Limit: limit, Observed: count}
		}
	}
	binding.appBindingLimit = 0
	binding.rehearsalCopy = nil
	if binding.RetryAt.IsZero() {
		binding.RetryAt = binding.CreatedAt
	}
	s.bindings[binding.ID] = cloneBinding(binding)
	s.targets[target] = binding.ID
	return cloneBinding(binding), true, nil
}

func (s *MemoryStore) GetBinding(_ context.Context, accountID, bindingID string) (Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	binding, ok := s.bindings[bindingID]
	if !ok || binding.AccountID != accountID {
		return Binding{}, ErrNotFound
	}
	return cloneBinding(binding), nil
}

func (s *MemoryStore) ListBindings(_ context.Context, accountID, databaseID string) ([]Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Binding, 0)
	for _, binding := range s.bindings {
		if binding.DatabaseNamespace() == accountID && binding.DatabaseID == databaseID && binding.State != BindingStateDeleted {
			items = append(items, cloneBinding(binding))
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

func (s *MemoryStore) DueBindings(_ context.Context, includeProvisioning bool, limit int, now time.Time) ([]Binding, error) {
	if limit < 1 || limit > 100 || now.IsZero() {
		return nil, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items := make([]Binding, 0)
	for _, binding := range s.bindings {
		provisioning := binding.State == BindingStateProvisioning || binding.State == BindingStateFailed
		rotationCleanup := binding.RotationCleanupReady &&
			(binding.State == BindingStateReady || binding.State == BindingStateRetiring)
		refresh, refreshQueued := s.rotationRefreshes[binding.ID]
		refreshQueued = refreshQueued && refresh.WakeID == binding.RotationWakeID
		rotationRefresh := bindingRotationNeedsRefresh(binding) && !refreshQueued
		if binding.State != BindingStateDeleting && !rotationCleanup && !rotationRefresh && (!includeProvisioning || !provisioning) {
			continue
		}
		if binding.RetryAt.After(now) || binding.LeaseUntil.After(now) {
			continue
		}
		items = append(items, cloneBinding(binding))
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].RetryAt.Equal(items[j].RetryAt) {
			return items[i].ID < items[j].ID
		}
		return items[i].RetryAt.Before(items[j].RetryAt)
	})
	if len(items) > limit {
		items = items[:limit]
	}
	return items, nil
}

func (s *MemoryStore) BeginBindingRotation(ctx context.Context, accountID, bindingID, wakeID string, now time.Time) (Binding, bool, error) {
	if accountID == "" || bindingID == "" || wakeID == "" || now.IsZero() {
		return Binding{}, false, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, false, intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok || binding.AccountID != accountID {
		return Binding{}, false, ErrNotFound
	}
	if s.bindingCutoverPinned(bindingID) {
		return Binding{}, false, ErrConflict
	}
	if binding.RotationPreviousGeneration > 0 && binding.RotationWakeID != "" {
		return cloneBinding(binding), false, nil
	}
	if binding.State != BindingStateReady || binding.CredentialGeneration < 1 || binding.CredentialGeneration == int64(^uint64(0)>>1) {
		return Binding{}, false, ErrConflict
	}
	binding.RotationPreviousGeneration = binding.CredentialGeneration
	binding.CredentialGeneration++
	binding.RotationWakeID = wakeID
	binding.RotationCleanupReady = false
	binding.State = BindingStateProvisioning
	binding.LastErrorCode = ""
	binding.LeaseToken = ""
	binding.LeaseUntil = time.Time{}
	binding.AttemptCount = 0
	binding.RetryAt = now
	binding.UpdatedAt = now
	s.bindings[bindingID] = binding
	return cloneBinding(binding), true, nil
}

func (s *MemoryStore) ClaimBinding(ctx context.Context, accountID, bindingID, leaseToken string, operation BindingState, now, leaseUntil time.Time) (Binding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok || binding.AccountID != accountID {
		return Binding{}, ErrNotFound
	}
	if s.bindingCutoverPinned(bindingID) {
		return Binding{}, ErrConflict
	}
	if leaseToken == "" || now.IsZero() || !leaseUntil.After(now) {
		return Binding{}, ErrInvalid
	}
	if !binding.LeaseUntil.IsZero() && binding.LeaseUntil.After(now) {
		return Binding{}, ErrConflict
	}
	switch operation {
	case BindingStateProvisioning:
		if (binding.State != BindingStateProvisioning && binding.State != BindingStateFailed) || binding.RetryAt.After(now) {
			return Binding{}, ErrConflict
		}
	case BindingStateRetiring:
		if !binding.RotationCleanupReady || binding.RotationPreviousGeneration < 1 ||
			(binding.State != BindingStateReady && binding.State != BindingStateRetiring) || binding.RetryAt.After(now) {
			return Binding{}, ErrConflict
		}
	case BindingStateDeleting:
		if binding.State == BindingStateDeleted {
			return Binding{}, ErrConflict
		}
	default:
		return Binding{}, ErrInvalid
	}
	if operation == BindingStateDeleting && binding.State != BindingStateDeleting {
		binding.AttemptCount = 0
	}
	if operation != binding.State {
		binding.LastErrorCode = ""
	}
	if binding.AttemptCount < 30 {
		binding.AttemptCount++
	}
	binding.State = operation
	binding.LeaseToken = leaseToken
	binding.LeaseUntil = leaseUntil
	binding.RetryAt = now
	binding.UpdatedAt = now
	s.bindings[bindingID] = binding
	return cloneBinding(binding), nil
}

func (s *MemoryStore) FinishBindingProvision(ctx context.Context, bindingID, leaseToken, providerIdentityID, credentialRef string, now time.Time) (Binding, error) {
	if leaseToken == "" || !validOpaqueID(providerIdentityID) || !validOpaqueID(credentialRef) || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok {
		return Binding{}, ErrNotFound
	}
	if binding.State != BindingStateProvisioning || binding.LeaseToken != leaseToken || !binding.LeaseUntil.After(now) {
		return Binding{}, ErrConflict
	}
	binding.ProviderIdentityID = providerIdentityID
	binding.CredentialRef = credentialRef
	if binding.Access == CredentialMigration && binding.RotationPreviousGeneration > 0 {
		binding.RotationCleanupReady = true
	}
	binding.State = BindingStateReady
	binding.LastErrorCode = ""
	binding.LeaseToken = ""
	binding.LeaseUntil = time.Time{}
	binding.AttemptCount = 0
	binding.RetryAt = now
	binding.UpdatedAt = now
	s.bindings[bindingID] = binding
	s.queueBindingRotationRefreshLocked(binding)
	return cloneBinding(binding), nil
}

func (s *MemoryStore) ReleaseBinding(ctx context.Context, bindingID, leaseToken string, next BindingState, errorCode string, now, retryAt time.Time) error {
	if leaseToken == "" || now.IsZero() || retryAt.Before(now) || !validErrorCode(errorCode) ||
		(next != BindingStateProvisioning && next != BindingStateDeleting && next != BindingStateRetiring && next != BindingStateFailed) {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok {
		return ErrNotFound
	}
	if binding.LeaseToken != leaseToken || !binding.LeaseUntil.After(now) {
		return ErrConflict
	}
	binding.State = next
	binding.LastErrorCode = errorCode
	binding.LeaseToken = ""
	binding.LeaseUntil = time.Time{}
	binding.RetryAt = retryAt
	binding.UpdatedAt = now
	s.bindings[bindingID] = binding
	return nil
}

func (s *MemoryStore) FinishBindingRotationCleanup(ctx context.Context, bindingID, leaseToken, wakeID string, now time.Time) (Binding, error) {
	if leaseToken == "" || wakeID == "" || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok {
		return Binding{}, ErrNotFound
	}
	if binding.State != BindingStateRetiring || binding.LeaseToken != leaseToken || !binding.LeaseUntil.After(now) ||
		binding.RotationWakeID != wakeID || !binding.RotationCleanupReady || binding.RotationPreviousGeneration < 1 {
		return Binding{}, ErrConflict
	}
	binding.State = BindingStateReady
	binding.RotationPreviousGeneration = 0
	binding.RotationWakeID = ""
	binding.RotationCleanupReady = false
	binding.LastErrorCode = ""
	binding.LeaseToken = ""
	binding.LeaseUntil = time.Time{}
	binding.AttemptCount = 0
	binding.RetryAt = now
	binding.UpdatedAt = now
	s.bindings[bindingID] = binding
	return cloneBinding(binding), nil
}

func (s *MemoryStore) FinishBindingDelete(ctx context.Context, bindingID, leaseToken string, now time.Time) (Binding, error) {
	if leaseToken == "" || now.IsZero() {
		return Binding{}, ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	unlockIntent, intentErr := db.LockMemoryIntent(ctx)
	if intentErr != nil {
		return Binding{}, intentErr
	}
	defer unlockIntent()
	binding, ok := s.bindings[bindingID]
	if !ok {
		return Binding{}, ErrNotFound
	}
	if binding.State != BindingStateDeleting || binding.LeaseToken != leaseToken || !binding.LeaseUntil.After(now) {
		return Binding{}, ErrConflict
	}
	binding.State = BindingStateDeleted
	binding.LastErrorCode = ""
	binding.LeaseToken = ""
	binding.LeaseUntil = time.Time{}
	binding.AttemptCount = 0
	binding.RetryAt = now
	binding.UpdatedAt = now
	binding.DeletedAt = &now
	binding.RotationPreviousGeneration = 0
	binding.RotationWakeID = ""
	binding.RotationCleanupReady = false
	delete(s.targets, bindingTarget(binding.AppID, binding.Scope, binding.EnvironmentKey))
	s.bindings[bindingID] = binding
	return cloneBinding(binding), nil
}

func validateBindingReservation(binding Binding) error {
	if binding.ID == "" || binding.AccountID == "" || binding.DatabaseID == "" || binding.AppID == "" ||
		!validBindingScope(binding.Scope) || !validEnvironmentKey(binding.EnvironmentKey) ||
		!binding.Access.Known() ||
		binding.CredentialGeneration != 1 || binding.State != BindingStateProvisioning ||
		binding.ProviderIdentityID != "" || binding.CredentialRef != "" || binding.LastErrorCode != "" ||
		binding.LeaseToken != "" || !binding.LeaseUntil.IsZero() || binding.AttemptCount != 0 ||
		binding.CreatedAt.IsZero() || binding.UpdatedAt.IsZero() || binding.DeletedAt != nil {
		return ErrInvalid
	}
	return nil
}

func bindingTarget(appID, scope, environmentKey string) string {
	return appID + "\x00" + scope + "\x00" + environmentKey
}

func sameBindingReservation(left, right Binding) bool {
	return left.AccountID == right.AccountID && left.DatabaseID == right.DatabaseID &&
		left.AppID == right.AppID && left.Scope == right.Scope &&
		left.EnvironmentKey == right.EnvironmentKey && left.Access == right.Access
}

func cloneBinding(binding Binding) Binding {
	if binding.DeletedAt != nil {
		deletedAt := *binding.DeletedAt
		binding.DeletedAt = &deletedAt
	}
	return binding
}
