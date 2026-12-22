package managedpostgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/google/uuid"
)

type BindingServiceOptions struct {
	LeaseDuration   time.Duration
	ProviderTimeout time.Duration
	RetryInterval   time.Duration
	// ProvisioningEnabled gates every binding operation. A binding works on a
	// database that already exists, so production passes the operations gate
	// here, not the new-database gate (ADR-20261103091657).
	ProvisioningEnabled func() bool
	// ProvisioningAllowed optionally narrows an enabled rollout to specific
	// accounts. It is intended for staging canaries; deletion remains
	// available regardless of this gate.
	ProvisioningAllowed func(context.Context, string) bool
	// MaxBindingsPerApp returns the live bindings one app of the account may
	// hold (ADR-20261110120000). Nil, or zero, leaves the count unbounded.
	MaxBindingsPerApp func(context.Context, string) (int, error)
	// ReleaseSecretsPinned reports whether the app's secrets in the scope are
	// pinned to an active project release (accountID, appID, scope). Nil
	// treats every app as unpinned.
	ReleaseSecretsPinned func(context.Context, string, string, string) (bool, error)
	Now                  func() time.Time
	NewID                func() string
	NewLeaseToken        func() string
	// Logger, when set, gets one line per provisioned binding with the time
	// each step took. Nil logs nothing.
	Logger *slog.Logger
}

// BindingService owns the recoverable saga between a provider credential and
// the encrypted app-secret row that exposes it to a workload. Provider calls
// and secret-store writes are deliberately separate: deterministic identities,
// idempotent sink references, and the persisted lease make every boundary safe
// to retry after a process crash.
type BindingService struct {
	registry             *Registry
	databases            Store
	bindings             BindingStore
	sink                 CredentialSink
	leaseDuration        time.Duration
	providerTimeout      time.Duration
	retryInterval        time.Duration
	provisioningEnabled  func() bool
	provisioningAllowed  func(context.Context, string) bool
	maxBindingsPerApp    func(context.Context, string) (int, error)
	releaseSecretsPinned func(context.Context, string, string, string) (bool, error)
	now                  func() time.Time
	newID                func() string
	newLeaseToken        func() string
	log                  *slog.Logger
}

type CreateBindingRequest struct {
	DatabaseAccountID string
	AccountID         string
	DatabaseID        string
	AppID             string
	Scope             string
	EnvironmentKey    string
	Access            CredentialAccess
	// PreviewSetup marks apid's PR preview setup, the only caller that may
	// bind a PR preview environment's database (ADR-20261102123523).
	PreviewSetup bool
}

func NewBindingService(registry *Registry, databases Store, bindings BindingStore, sink CredentialSink, options BindingServiceOptions) (*BindingService, error) {
	if registry == nil || databases == nil || bindings == nil || sink == nil {
		return nil, ErrInvalid
	}
	if options.LeaseDuration == 0 {
		options.LeaseDuration = defaultLeaseDuration
	}
	if options.ProviderTimeout == 0 {
		options.ProviderTimeout = defaultProviderTimeout
	}
	if options.RetryInterval == 0 {
		options.RetryInterval = defaultPollInterval
	}
	if options.ProvisioningEnabled == nil {
		options.ProvisioningEnabled = func() bool { return false }
	}
	if options.ProvisioningAllowed == nil {
		options.ProvisioningAllowed = func(context.Context, string) bool { return true }
	}
	if options.LeaseDuration < time.Second || options.ProviderTimeout < time.Second || options.RetryInterval < time.Second {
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
	return &BindingService{
		registry:             registry,
		databases:            databases,
		bindings:             bindings,
		sink:                 sink,
		leaseDuration:        options.LeaseDuration,
		providerTimeout:      options.ProviderTimeout,
		retryInterval:        options.RetryInterval,
		provisioningEnabled:  options.ProvisioningEnabled,
		provisioningAllowed:  options.ProvisioningAllowed,
		maxBindingsPerApp:    options.MaxBindingsPerApp,
		releaseSecretsPinned: options.ReleaseSecretsPinned,
		now:                  options.Now,
		newID:                options.NewID,
		newLeaseToken:        options.NewLeaseToken,
		log:                  options.Logger,
	}, nil
}

func (s *BindingService) Create(ctx context.Context, request CreateBindingRequest) (Binding, error) {
	binding, _, err := s.CreateWithResult(ctx, request)
	return binding, err
}

// CreateWithResult is the same idempotent binding operation as Create, but
// also reports whether this invocation reserved a new binding row. Deploy
// orchestration uses that bit to compensate only rows it created when a
// later manifest dependency fails; pre-existing customer bindings are never
// deleted during rollback.
func (s *BindingService) CreateWithResult(ctx context.Context, request CreateBindingRequest) (Binding, bool, error) {
	return s.createWithResult(ctx, request, nil)
}

func (s *BindingService) createWithResult(ctx context.Context, request CreateBindingRequest, copy *AppRehearsalCopy) (Binding, bool, error) {
	if !s.provisioningEnabled() {
		return Binding{}, false, ErrProvisioningClosed
	}
	if request.AccountID == "" || request.DatabaseID == "" || request.AppID == "" ||
		!validBindingScope(request.Scope) || !validEnvironmentKey(request.EnvironmentKey) ||
		!request.Access.Known() {
		return Binding{}, false, ErrInvalid
	}
	if err := customerBindingEnvironmentKeyError(request.EnvironmentKey); err != nil {
		return Binding{}, false, err
	}
	if !s.provisioningAllowed(ctx, request.AccountID) {
		return Binding{}, false, ErrProvisioningClosed
	}
	var database Database
	var err error
	if copy != nil {
		database, err = copy.read(ctx, s.databases)
	} else {
		database, err = customerDatabase(ctx, s.databases, bindingRequestNamespace(request), request.DatabaseID)
	}
	if err != nil {
		return Binding{}, false, err
	}
	if !database.Preview.IsZero() && !request.PreviewSetup {
		return Binding{}, false, ErrPreviewDatabase
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Binding{}, false, err
	}
	if err := backend.SupportsBindingAccess(database.Spec, request.Access); err != nil {
		return Binding{}, false, err
	}
	if s.releaseSecretsPinned != nil {
		pinned, err := s.releaseSecretsPinned(ctx, request.AccountID, request.AppID, request.Scope)
		if err != nil {
			return Binding{}, false, err
		}
		if pinned {
			return Binding{}, false, ErrReleaseSecretsPinned
		}
	}
	appBindingLimit := 0
	if s.maxBindingsPerApp != nil {
		if appBindingLimit, err = s.maxBindingsPerApp(ctx, request.AccountID); err != nil {
			return Binding{}, false, err
		}
	}
	now := s.now()
	binding, created, err := s.bindings.ReserveBinding(ctx, Binding{
		appBindingLimit:      appBindingLimit,
		rehearsalCopy:        copy,
		ID:                   s.newID(),
		AccountID:            request.AccountID,
		DatabaseAccountID:    database.AccountID,
		DatabaseID:           request.DatabaseID,
		AppID:                request.AppID,
		Scope:                request.Scope,
		EnvironmentKey:       request.EnvironmentKey,
		Access:               request.Access,
		CredentialGeneration: 1,
		State:                BindingStateProvisioning,
		RetryAt:              now,
		CreatedAt:            now,
		UpdatedAt:            now,
	})
	if err != nil {
		return Binding{}, false, err
	}
	if binding.DatabaseID != request.DatabaseID || binding.AppID != request.AppID ||
		binding.Scope != request.Scope || binding.EnvironmentKey != request.EnvironmentKey || binding.Access != request.Access {
		return Binding{}, false, ErrConflict
	}
	if binding.State == BindingStateReady {
		return binding, created, nil
	}
	if binding.State == BindingStateDeleting || binding.State == BindingStateDeleted {
		return Binding{}, false, ErrConflict
	}
	// A database may still be provisioning. Reserve the durable binding now so
	// the binding reconciler can inject DATABASE_URL as soon as it is ready.
	if database.State == StateProvisioning {
		return binding, created, nil
	}
	ready, err := s.reconcile(ctx, request.AccountID, binding.ID, copy)
	if err != nil {
		// Preserve the reserved row identity so callers can compensate a
		// failed multi-binding operation without guessing which row was
		// created. The legacy Create wrapper still exposes only the error.
		return binding, created, err
	}
	return ready, created, nil
}

// Rotate creates a new provider identity and replaces the managed app secret.
// The previous generation remains valid until the scheduler confirms that a
// rolling runtime refresh has completed; retries reuse the persisted wake ID
// and generation rather than creating another credential.
func (s *BindingService) Rotate(ctx context.Context, accountID, bindingID string) (Binding, error) {
	if !s.provisioningEnabled() || !s.provisioningAllowed(ctx, accountID) {
		return Binding{}, ErrProvisioningClosed
	}
	binding, err := s.Get(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	if binding.Access != CredentialMigration {
		if _, ok := s.bindings.(BindingRotationRefreshStore); !ok {
			return Binding{}, ErrUnsupported
		}
	}
	if binding.RotationPreviousGeneration == 0 {
		if binding.State != BindingStateReady {
			return Binding{}, ErrConflict
		}
		binding, _, err = s.bindings.BeginBindingRotation(ctx, accountID, bindingID, s.newID(), s.now())
		if err != nil {
			return Binding{}, err
		}
	}
	if binding.RotationPreviousGeneration < 1 || binding.RotationWakeID == "" {
		return Binding{}, ErrConflict
	}
	switch binding.State {
	case BindingStateProvisioning, BindingStateFailed:
		return s.Reconcile(ctx, accountID, bindingID)
	case BindingStateReady, BindingStateRetiring:
		return s.reconcileRotationRefresh(ctx, binding)
	default:
		return Binding{}, ErrConflict
	}
}

func (s *BindingService) Reconcile(ctx context.Context, accountID, bindingID string) (Binding, error) {
	return s.reconcile(ctx, accountID, bindingID, nil)
}

func (s *BindingService) reconcile(ctx context.Context, accountID, bindingID string, copy *AppRehearsalCopy) (Binding, error) {
	binding, err := s.bindings.GetBinding(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	switch binding.State {
	case BindingStateReady:
		return binding, nil
	case BindingStateProvisioning, BindingStateFailed:
		if !s.provisioningEnabled() || !s.provisioningAllowed(ctx, accountID) {
			return Binding{}, ErrUnavailable
		}
	case BindingStateDeleting, BindingStateRetiring, BindingStateDeleted:
		return Binding{}, ErrConflict
	default:
		return Binding{}, ErrConflict
	}
	// A private clone binding is prepared by its owning worker and atomic
	// receipt sink. Ordinary reconciliation must not issue credentials or
	// invalidate the source app's runtime configuration while it is pending.
	if copy != nil {
		if !copy.ownsBinding(binding) {
			return Binding{}, ErrConflict
		}
		if _, err := copy.read(ctx, s.databases); err != nil {
			return Binding{}, err
		}
	} else if _, err := customerDatabase(ctx, s.databases, binding.DatabaseNamespace(), binding.DatabaseID); err != nil {
		return Binding{}, err
	}

	now := s.now()
	binding, err = s.bindings.ClaimBinding(ctx, accountID, bindingID, s.newLeaseToken(), BindingStateProvisioning, now, now.Add(s.leaseDuration))
	if err != nil {
		return Binding{}, err
	}
	database, err := s.databases.Get(ctx, binding.DatabaseNamespace(), binding.DatabaseID)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "database_unavailable", normalizeProviderError(err), time.Hour)
	}
	if database.State == StateProvisioning {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateProvisioning, "database_not_ready", ErrConflict, s.retryInterval)
	}
	if database.State != StateReady || database.ProviderResourceID == "" {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "database_not_ready", ErrConflict, time.Hour)
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "backend_unavailable", ErrUnavailable, time.Hour)
	}
	if err := backend.SupportsBindingAccess(database.Spec, binding.Access); err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "credential_access_unsupported", err, time.Hour)
	}

	credentialRequest := bindingCredentialRequest(binding, databaseDataResource(database))
	if err := s.attachBindingTimeouts(ctx, backend.Provider, &credentialRequest); err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "timeout_policy_unavailable", ErrUnavailable, s.retryInterval)
	}
	if credentialRequest.CustomRoles, credentialRequest.CustomRoleDefault, err = customRoleGrants(ctx, s.databases, backend, database, binding.Access, s.providerTimeout); err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "custom_roles_unavailable", ErrUnavailable, s.retryInterval)
	}
	timedContext, times := WithStageTimes(ctx)
	started := time.Now()
	providerContext, cancel := context.WithTimeout(timedContext, s.providerTimeout)
	material, err := issueAdmittedCredentials(providerContext, backend.Provider, credentialRequest)
	cancel()
	TimeStage(timedContext, "credential_issue", started)
	if err != nil {
		return Binding{}, s.releaseProviderError(ctx, binding, BindingStateFailed, "credential_issue", err)
	}
	if err := material.Validate(); err != nil {
		clearCredentialMaterial(&material)
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "credential_invalid", ErrUnavailable, time.Hour)
	}
	defer clearCredentialMaterial(&material)

	sealStarted := time.Now()
	credentialRef, err := s.putCredential(ctx, binding, material)
	TimeStage(timedContext, "secret_write", sealStarted)
	if err != nil {
		normalized := normalizeProviderError(err)
		delay := retryDelay(normalized, binding.AttemptCount)
		if errors.Is(normalized, ErrConflict) || errors.Is(normalized, ErrInvalid) {
			delay = time.Hour
		}
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "secret_write_failed", normalized, delay)
	}
	if !validOpaqueID(credentialRef) {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateFailed, "secret_ref_invalid", ErrUnavailable, time.Hour)
	}
	finishStarted := time.Now()
	ready, err := s.finishProvision(ctx, binding, material.ProviderIdentityID, credentialRef)
	TimeStage(timedContext, "finish", finishStarted)
	if err == nil && s.log != nil {
		attrs := append([]any{"binding_id", binding.ID, "database_id", binding.DatabaseID, "access", string(binding.Access),
			"total_ms", time.Since(started).Milliseconds()}, times.LogAttrs()...)
		s.log.Info("managed postgres binding provisioned", attrs...)
	}
	return ready, err
}

func (s *BindingService) Delete(ctx context.Context, accountID, bindingID string) (Binding, error) {
	binding, err := s.Get(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	return s.deleteBinding(ctx, accountID, binding)
}

// DeleteEnvironmentCloneTargetBinding revokes a binding on a database a full
// environment clone restored for its stage (ADR-20261024224230). Once that
// stage is deleted the database is no longer customer-visible, so the clone's
// operation names it instead.
func (s *BindingService) DeleteEnvironmentCloneTargetBinding(ctx context.Context, accountID, bindingID, operationID string) (Binding, error) {
	binding, err := s.bindings.GetBinding(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	database, err := s.databases.Get(ctx, binding.DatabaseNamespace(), binding.DatabaseID)
	if err != nil {
		return Binding{}, err
	}
	if operationID == "" || database.EnvironmentCloneOperationID != operationID {
		return Binding{}, ErrConflict
	}
	return s.deleteBinding(ctx, accountID, binding)
}

// ListEnvironmentCloneTargetBindings lists every binding of a database a full
// environment clone restored, whether or not its stage still exists.
func (s *BindingService) ListEnvironmentCloneTargetBindings(ctx context.Context, accountID, databaseID, operationID string) ([]Binding, error) {
	if accountID == "" || databaseID == "" {
		return nil, ErrInvalid
	}
	database, err := s.databases.Get(ctx, accountID, databaseID)
	if err != nil {
		return nil, err
	}
	if operationID == "" || database.EnvironmentCloneOperationID != operationID {
		return nil, ErrConflict
	}
	return s.bindings.ListBindings(ctx, accountID, databaseID)
}

func (s *BindingService) deleteBinding(ctx context.Context, accountID string, binding Binding) (Binding, error) {
	if binding.State == BindingStateDeleted {
		return binding, nil
	}
	now := s.now()
	binding, err := s.bindings.ClaimBinding(ctx, accountID, binding.ID, s.newLeaseToken(), BindingStateDeleting, now, now.Add(s.leaseDuration))
	if err != nil {
		return Binding{}, err
	}
	database, err := s.databases.Get(ctx, binding.DatabaseNamespace(), binding.DatabaseID)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateDeleting, "database_unavailable", normalizeProviderError(err), time.Hour)
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateDeleting, "backend_unavailable", ErrUnavailable, time.Hour)
	}
	if database.ProviderResourceID == "" {
		// No provider credential can exist before the database has a provider
		// resource. Finish the durable binding deletion locally.
		return s.finishDelete(ctx, binding)
	}
	if database.State == StateProvisioning {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateDeleting, "database_not_ready", ErrConflict, time.Hour)
	}

	for _, generation := range []int64{binding.CredentialGeneration, binding.RotationPreviousGeneration} {
		if generation < 1 {
			continue
		}
		credentialRequest := bindingCredentialRequestForGeneration(binding, databaseDataResource(database), generation)
		providerContext, cancel := context.WithTimeout(ctx, s.providerTimeout)
		err = backend.Provider.RevokeCredentials(providerContext, credentialRequest)
		cancel()
		if err != nil && !errors.Is(err, ErrNotFound) {
			return Binding{}, s.releaseProviderError(ctx, binding, BindingStateDeleting, "credential_revoke", err)
		}
	}
	if err := s.deleteCredential(ctx, binding); err != nil {
		normalized := normalizeProviderError(err)
		delay := retryDelay(normalized, binding.AttemptCount)
		if errors.Is(normalized, ErrConflict) || errors.Is(normalized, ErrInvalid) {
			delay = time.Hour
		}
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateDeleting, "secret_delete_failed", normalized, delay)
	}
	return s.finishDelete(ctx, binding)
}

// revokeRetiredCredentials revokes every provider credential generation of
// a binding a rollback database switch deleted (ADR-20261023181931). A
// database that no longer exists took its credentials with it.
func (s *BindingService) revokeRetiredCredentials(ctx context.Context, binding Binding) error {
	database, err := s.databases.Get(ctx, binding.DatabaseNamespace(), binding.DatabaseID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if database.ProviderResourceID == "" {
		return nil
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return ErrUnavailable
	}
	for _, generation := range []int64{binding.CredentialGeneration, binding.RotationPreviousGeneration} {
		if generation < 1 {
			continue
		}
		providerContext, cancel := context.WithTimeout(ctx, s.providerTimeout)
		err := backend.Provider.RevokeCredentials(providerContext, bindingCredentialRequestForGeneration(binding, databaseDataResource(database), generation))
		cancel()
		if err != nil && !errors.Is(err, ErrNotFound) {
			return normalizeProviderError(err)
		}
	}
	return nil
}

// ReconcileRotationCleanup retires the old provider identity only after the
// scheduler has marked the rotation wake as delivered. Revoke is idempotent,
// so an expired lease or process crash is safe to retry.
func (s *BindingService) ReconcileRotationCleanup(ctx context.Context, accountID, bindingID string) (Binding, error) {
	binding, err := s.bindings.GetBinding(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	if binding.RotationPreviousGeneration < 1 || binding.RotationWakeID == "" || !binding.RotationCleanupReady {
		return binding, nil
	}
	now := s.now()
	binding, err = s.bindings.ClaimBinding(ctx, accountID, bindingID, s.newLeaseToken(), BindingStateRetiring, now, now.Add(s.leaseDuration))
	if err != nil {
		return Binding{}, err
	}
	database, err := s.databases.Get(ctx, binding.DatabaseNamespace(), binding.DatabaseID)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateRetiring, "database_unavailable", normalizeProviderError(err), time.Hour)
	}
	if database.ProviderResourceID == "" {
		return s.finishBindingRotationCleanup(ctx, binding)
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Binding{}, s.releaseKnownError(ctx, binding, BindingStateRetiring, "backend_unavailable", ErrUnavailable, time.Hour)
	}
	request := bindingCredentialRequestForGeneration(binding, databaseDataResource(database), binding.RotationPreviousGeneration)
	providerContext, cancel := context.WithTimeout(ctx, s.providerTimeout)
	err = backend.Provider.RevokeCredentials(providerContext, request)
	cancel()
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Binding{}, s.releaseProviderError(ctx, binding, BindingStateRetiring, "rotation_revoke", err)
	}
	return s.finishBindingRotationCleanup(ctx, binding)
}

func (s *BindingService) Get(ctx context.Context, accountID, bindingID string) (Binding, error) {
	binding, err := s.bindings.GetBinding(ctx, accountID, bindingID)
	if err != nil {
		return Binding{}, err
	}
	if _, err := customerDatabase(ctx, s.databases, binding.DatabaseNamespace(), binding.DatabaseID); err != nil {
		return Binding{}, err
	}
	return binding, nil
}

func (s *BindingService) List(ctx context.Context, accountID, databaseID string) ([]Binding, error) {
	if accountID == "" || databaseID == "" {
		return nil, ErrInvalid
	}
	if _, err := customerDatabase(ctx, s.databases, accountID, databaseID); err != nil {
		return nil, err
	}
	return s.bindings.ListBindings(ctx, accountID, databaseID)
}

func (s *BindingService) releaseProviderError(ctx context.Context, binding Binding, next BindingState, stage string, providerErr error) error {
	normalized := normalizeProviderError(providerErr)
	code := stage + "_" + providerErrorCode(providerErr)
	s.logProviderError(binding, stage, code, providerErr)
	return s.releaseKnownError(ctx, binding, next, code, withLoggableReason(normalized, providerErr), retryDelay(normalized, binding.AttemptCount))
}

// logProviderError records why a binding's provider step failed. Callers and
// the stored code only see the normalized sentinel ("unavailable"), so without
// this a timed-out credential revoke left nothing to go on (2026-12-04: branch
// resets failed while every Neon connect stalled ~9 s on dead IPv6). Raw
// provider text stays unlogged: only the adapter's operator reason and the
// context failure class.
func (s *BindingService) logProviderError(binding Binding, stage, code string, providerErr error) {
	if s.log == nil {
		return
	}
	s.log.Warn("managed postgres binding provider step failed",
		"binding_id", binding.ID, "database_id", binding.DatabaseID, "access", string(binding.Access),
		"stage", stage, "code", code, "attempt", binding.AttemptCount,
		"cause", providerFailureClass(providerErr), "reason", LoggableReason(providerErr))
}

func (s *BindingService) releaseKnownError(ctx context.Context, binding Binding, next BindingState, code string, operationErr error, delay time.Duration) error {
	now := s.now()
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	if err := s.bindings.ReleaseBinding(finishContext, binding.ID, binding.LeaseToken, next, code, now, now.Add(delay)); err != nil {
		return errors.Join(operationErr, fmt.Errorf("release managed postgres binding lease: %w", err))
	}
	return operationErr
}

func (s *BindingService) putCredential(ctx context.Context, binding Binding, material CredentialMaterial) (string, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.sink.Put(finishContext, binding, material)
}

func (s *BindingService) deleteCredential(ctx context.Context, binding Binding) error {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.sink.Delete(finishContext, binding)
}

func (s *BindingService) finishProvision(ctx context.Context, binding Binding, providerIdentityID, credentialRef string) (Binding, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.bindings.FinishBindingProvision(finishContext, binding.ID, binding.LeaseToken, providerIdentityID, credentialRef, s.now())
}

func (s *BindingService) finishDelete(ctx context.Context, binding Binding) (Binding, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.bindings.FinishBindingDelete(finishContext, binding.ID, binding.LeaseToken, s.now())
}

func (s *BindingService) finishBindingRotationCleanup(ctx context.Context, binding Binding) (Binding, error) {
	finishContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultStoreTimeout)
	defer cancel()
	return s.bindings.FinishBindingRotationCleanup(finishContext, binding.ID, binding.LeaseToken, binding.RotationWakeID, s.now())
}

func bindingCredentialRequest(binding Binding, providerResourceID string) CredentialRequest {
	return bindingCredentialRequestForGeneration(binding, providerResourceID, binding.CredentialGeneration)
}

func bindingCredentialRequestForGeneration(binding Binding, providerResourceID string, generation int64) CredentialRequest {
	binding.CredentialGeneration = generation
	identityKey := bindingCredentialIdentity(binding)
	return CredentialRequest{
		ProviderResourceID: providerResourceID,
		ConnectionLimit:    binding.ConnectionLimit,
		BindingID:          binding.ID,
		IdentityKey:        identityKey,
		Access:             binding.Access,
		IdempotencyKey:     "credentials-" + identityKey,
	}
}

func bindingCredentialIdentity(binding Binding) string {
	sum := sha256.Sum256([]byte(binding.ID + "\x00" + strconv.FormatInt(binding.CredentialGeneration, 10)))
	return "gregale-binding-" + hex.EncodeToString(sum[:20])
}

func issueAdmittedCredentials(ctx context.Context, provider Provider, request CredentialRequest) (CredentialMaterial, error) {
	if request.ConnectionLimit == 0 {
		return provider.IssueCredentials(ctx, request)
	}
	bounded, ok := provider.(BoundedCredentialProvider)
	if !ok {
		return CredentialMaterial{}, ErrUnsupported
	}
	return bounded.IssueBoundedCredentials(ctx, request)
}

func clearCredentialMaterial(material *CredentialMaterial) {
	if material == nil {
		return
	}
	material.Username = ""
	material.ProviderIdentityID = ""
	material.Password = ""
	material.Database = ""
	material.TLSMode = ""
	material.RootCertificatePEM = ""
	material.Endpoints = nil
}

func bindingRequestNamespace(r CreateBindingRequest) string {
	if r.DatabaseAccountID != "" {
		return r.DatabaseAccountID
	}
	return r.AccountID
}

// CutoverVerifier is implemented by a credential sink that can report whether
// it can verify a credential staged for a database switch.
type CutoverVerifier interface {
	CanVerifyCutoverCredentials() bool
}

// CanVerifyCutoverCredentials reports whether a database switch staged now
// could pass its verification phase. A sink that does not say is trusted, as
// before.
func (s *BindingService) CanVerifyCutoverCredentials() bool {
	if s == nil {
		return false
	}
	if v, ok := s.sink.(CutoverVerifier); ok {
		return v.CanVerifyCutoverCredentials()
	}
	return true
}
