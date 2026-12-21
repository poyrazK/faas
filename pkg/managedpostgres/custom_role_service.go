package managedpostgres

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"
)

// CustomRoleService owns custom-role declarations (ADR-20261116213000): it
// validates and stores them, then applies the database's whole declaration
// through the provider. A failed apply leaves rows unsettled for the binding
// reconciler's sweep to retry.
type CustomRoleService struct {
	registry        *Registry
	databases       Store
	store           CustomRoleStore
	providerTimeout time.Duration
	now             func() time.Time
}

// CustomRoleServiceOptions configures a CustomRoleService.
type CustomRoleServiceOptions struct {
	ProviderTimeout time.Duration
	Now             func() time.Time
}

// SaveCustomRoleRequest declares or replaces one role.
type SaveCustomRoleRequest struct {
	AccountID  string
	DatabaseID string
	Name       string
	BypassRLS  bool
	GrantedTo  []CredentialAccess
	MemberOf   []string
	// DefaultFor lists the access modes whose logins start as this role.
	// nil keeps the role's current defaults that are still granted, so a
	// client that does not know the field never clears it.
	DefaultFor *[]CredentialAccess
}

// NewCustomRoleService needs a store that also persists declarations.
func NewCustomRoleService(registry *Registry, databases Store, options CustomRoleServiceOptions) (*CustomRoleService, error) {
	store, ok := databases.(CustomRoleStore)
	if registry == nil || !ok {
		return nil, ErrInvalid
	}
	if options.ProviderTimeout == 0 {
		options.ProviderTimeout = defaultProviderTimeout
	}
	if options.Now == nil {
		options.Now = func() time.Time { return time.Now().UTC() }
	}
	return &CustomRoleService{registry: registry, databases: databases, store: store, providerTimeout: options.ProviderTimeout, now: options.Now}, nil
}

// List returns the database's declared roles.
func (s *CustomRoleService) List(ctx context.Context, accountID, databaseID string) ([]CustomRole, error) {
	if _, err := customerDatabase(ctx, s.databases, accountID, databaseID); err != nil {
		return nil, err
	}
	return s.store.ListCustomRoles(ctx, accountID, databaseID)
}

// Save declares or replaces a role and applies the declaration. A refusal
// returns an error. When the apply could not finish the role is returned
// pending with LastError set, and the reconciler retries it.
func (s *CustomRoleService) Save(ctx context.Context, request SaveCustomRoleRequest) (CustomRole, error) {
	if err := ValidateCustomRoleName(request.Name); err != nil {
		return CustomRole{}, err
	}
	grants, err := NormalizeCustomRoleGrants(request.GrantedTo)
	if err != nil {
		return CustomRole{}, err
	}
	parents, err := normalizeNames(request.MemberOf)
	if err != nil {
		return CustomRole{}, err
	}
	database, backend, err := s.backendFor(ctx, request.AccountID, request.DatabaseID)
	if err != nil {
		return CustomRole{}, err
	}
	if database.State != StateReady || database.ProviderResourceID == "" {
		return CustomRole{}, ErrConflict
	}
	defaults, err := s.defaultsFor(ctx, request, grants)
	if err != nil {
		return CustomRole{}, err
	}
	role, err := s.store.SaveCustomRole(ctx, CustomRole{
		AccountID: request.AccountID, DatabaseID: request.DatabaseID, Name: request.Name,
		BypassRLS: request.BypassRLS, GrantedTo: grants, MemberOf: parents, DefaultFor: defaults,
	}, CustomRolesMax, s.now())
	if err != nil {
		return CustomRole{}, err
	}
	if err := s.apply(ctx, database, backend); err != nil {
		return role, err
	}
	return s.find(ctx, request.AccountID, request.DatabaseID, request.Name, role)
}

// defaultsFor resolves a request's DefaultFor: given, it is validated
// against grants; absent, the role's current defaults that grants still
// cover are kept.
func (s *CustomRoleService) defaultsFor(ctx context.Context, request SaveCustomRoleRequest, grants []CredentialAccess) ([]CredentialAccess, error) {
	if request.DefaultFor != nil {
		return NormalizeCustomRoleDefaults(*request.DefaultFor, grants)
	}
	roles, err := s.store.ListCustomRoles(ctx, request.AccountID, request.DatabaseID)
	if err != nil {
		return nil, err
	}
	var kept []CredentialAccess
	for _, role := range roles {
		if role.Name != request.Name || role.State == CustomRoleDeleting {
			continue
		}
		for _, access := range role.DefaultFor {
			if slices.Contains(grants, access) {
				kept = append(kept, access)
			}
		}
	}
	return NormalizeCustomRoleDefaults(kept, grants)
}

// Delete removes a role from the declaration and drops it from the database.
func (s *CustomRoleService) Delete(ctx context.Context, accountID, databaseID, name string) (CustomRole, error) {
	if err := ValidateCustomRoleName(name); err != nil {
		return CustomRole{}, err
	}
	database, backend, err := s.backendFor(ctx, accountID, databaseID)
	if err != nil {
		return CustomRole{}, err
	}
	role, err := s.store.DeleteCustomRole(ctx, accountID, databaseID, name, s.now())
	if err != nil {
		return CustomRole{}, err
	}
	if database.State != StateReady || database.ProviderResourceID == "" {
		return role, nil
	}
	if err := s.apply(ctx, database, backend); err != nil {
		return role, err
	}
	return s.find(ctx, accountID, databaseID, name, role)
}

// Reconcile applies one database's declaration again. It reads the database
// without the customer view: a restore drill or rehearsal copy inherits its
// source's declaration (amendment 3) and must settle too.
func (s *CustomRoleService) Reconcile(ctx context.Context, accountID, databaseID string) error {
	database, err := s.databases.Get(ctx, accountID, databaseID)
	if err != nil {
		return err
	}
	backend, err := s.backendOf(database)
	if err != nil {
		// Move the rows back so a backend that cannot apply never holds the
		// head of the sweep's queue: a backend without custom roles for
		// hours, a resolve failure (a fingerprint rotating) by the usual
		// backoff.
		code, retry := "backend_unavailable", retryDelay(ErrUnavailable, 1)
		if errors.Is(err, ErrCustomRolesUnsupported) {
			code, retry = "custom_roles_unsupported", customRoleBackendRetry
		}
		now := s.now()
		return errors.Join(err, s.store.FailCustomRoleApply(context.WithoutCancel(ctx), accountID, databaseID, code, now.Add(retry), now))
	}
	if database.State != StateReady || database.ProviderResourceID == "" {
		return s.store.FailCustomRoleApply(ctx, accountID, databaseID, customRoleNotReady, s.now().Add(time.Minute), s.now())
	}
	return s.apply(ctx, database, backend)
}

// Sweep reconciles the databases with unsettled declarations.
func (s *CustomRoleService) Sweep(ctx context.Context, limit int) error {
	due, err := s.store.DueCustomRoleDatabases(ctx, limit, s.now())
	if err != nil {
		return err
	}
	var sweepErrors []error
	for _, item := range due {
		if err := s.Reconcile(ctx, item.AccountID, item.DatabaseID); err != nil && !errors.Is(err, ErrNotFound) {
			sweepErrors = append(sweepErrors, err)
		}
	}
	return errors.Join(sweepErrors...)
}

func (s *CustomRoleService) backendFor(ctx context.Context, accountID, databaseID string) (Database, Backend, error) {
	database, err := customerDatabase(ctx, s.databases, accountID, databaseID)
	if err != nil {
		return Database{}, Backend{}, err
	}
	backend, err := s.backendOf(database)
	if err != nil {
		return Database{}, Backend{}, err
	}
	return database, backend, nil
}

func (s *CustomRoleService) backendOf(database Database) (Backend, error) {
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return Backend{}, err
	}
	if _, ok := backend.Provider.(CustomRoleApplier); !ok {
		return Backend{}, ErrCustomRolesUnsupported
	}
	return backend, nil
}

func (s *CustomRoleService) find(ctx context.Context, accountID, databaseID, name string, fallback CustomRole) (CustomRole, error) {
	roles, err := s.store.ListCustomRoles(ctx, accountID, databaseID)
	if err != nil {
		return fallback, err
	}
	for _, role := range roles {
		if role.Name == name {
			return role, nil
		}
	}
	// A settled delete removes the row.
	fallback.State, fallback.LastError = CustomRoleDeleted, ""
	return fallback, nil
}

// apply sends the whole declaration to the provider and settles the
// revisions it read.
func (s *CustomRoleService) apply(ctx context.Context, database Database, backend Backend) error {
	applier, ok := backend.Provider.(CustomRoleApplier)
	if !ok {
		return ErrCustomRolesUnsupported
	}
	roles, err := s.store.ListCustomRoles(ctx, database.AccountID, database.ID)
	if err != nil {
		return err
	}
	return applyCustomRoleDeclaration(ctx, s.store, applier, database, roles, s.providerTimeout, s.now)
}

// applyCustomRoleDeclaration applies roles, the database's whole declaration,
// within timeout and settles the revisions it read. A failure is recorded on
// the unsettled rows with its code and the attempt's backoff; only a
// BYPASSRLS refusal is returned, anything else is retried by the sweep.
func applyCustomRoleDeclaration(ctx context.Context, store CustomRoleStore, applier CustomRoleApplier, database Database, roles []CustomRole, timeout time.Duration, clock func() time.Time) error {
	applied := make(map[string]int64, len(roles))
	attempt := 0
	for _, role := range roles {
		applied[role.Name] = role.Revision
		attempt = max(attempt, role.AttemptCount)
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	applyErr := applier.ApplyCustomRoles(callCtx, databaseDataResource(database), DesiredCustomRoles(roles))
	cancel()
	now := clock()
	if applyErr != nil {
		code := providerErrorCode(applyErr)
		switch {
		case errors.Is(applyErr, ErrBypassRLSConflict):
			code = "bypass_rls_conflict"
		case errors.Is(applyErr, ErrBypassRLSUnavailable):
			code = "bypass_rls_unavailable"
		}
		retryAt := now.Add(retryDelay(normalizeProviderError(applyErr), int32(attempt+1)))
		if err := store.FailCustomRoleApply(context.WithoutCancel(ctx), database.AccountID, database.ID, code, retryAt, now); err != nil {
			return errors.Join(applyErr, err)
		}
		if errors.Is(applyErr, ErrBypassRLSConflict) || errors.Is(applyErr, ErrBypassRLSUnavailable) {
			return applyErr
		}
		// Anything else is retried by the reconciler; the rows say why.
		return nil
	}
	return store.FinishCustomRoleApply(context.WithoutCancel(ctx), database.AccountID, database.ID, applied, now)
}

// customRoleNotReady records that the database was not ready to apply. It is
// a deferral, not an attempt: it never raises attempt_count, so a copy still
// provisioning keeps its declarations untried for adoption at first issue.
const customRoleNotReady = "database_not_ready"

// customRoleBackendRetry is how long rows wait when their database's backend
// cannot apply custom roles.
const customRoleBackendRetry = 6 * time.Hour

// customRoleGrants names the declared roles a login of access on database
// receives when issued, and the one it starts as ("" for none). Stores
// without declarations grant none. On a copy with unsettled declarations it
// first applies them through backend, so the roles the copy carried over are
// adopted (re-marked for the copy) before the login is granted them.
func customRoleGrants(ctx context.Context, databases Store, backend Backend, database Database, access CredentialAccess, timeout time.Duration) (CustomRoleGrants, string, error) {
	store, ok := databases.(CustomRoleStore)
	if !ok {
		return "", "", nil
	}
	roles, err := store.ListCustomRoles(ctx, database.AccountID, database.ID)
	if errors.Is(err, ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	if adoptCopiedCustomRoles(ctx, store, backend, database, roles, timeout) {
		if roles, err = store.ListCustomRoles(ctx, database.AccountID, database.ID); err != nil {
			return "", "", err
		}
	}
	return CustomRoleGrantsFor(roles, access), CustomRoleDefaultFor(roles, access), nil
}

// customRoleAdoptTimeout bounds the apply credential issue makes on a copy,
// a fraction of the provider timeout the credential call that follows also
// has, so both fit the binding lease.
func customRoleAdoptTimeout(providerTimeout time.Duration) time.Duration {
	return max(providerTimeout/4, time.Second)
}

// adoptCopiedCustomRoles applies a ready copy's inherited declarations before
// a credential is issued on it (ADR-20261116213000 amendment 3): the login
// paths grant only roles marked for the copy, and the roles a copy carried
// over are still marked for its source. It acts only while every unsettled
// row is untried (no attempt; waiting for the copy to become ready is not
// one), so a declaration the sweep is backing off never slows credential
// issue. It is best
// effort through the sweep's own apply: a failure is recorded with its code
// and backoff, and the credential is issued as before. It reports whether
// the declarations were settled.
func adoptCopiedCustomRoles(ctx context.Context, store CustomRoleStore, backend Backend, database Database, roles []CustomRole, providerTimeout time.Duration) bool {
	applier, ok := backend.Provider.(CustomRoleApplier)
	if !ok || database.RestoreSourceDatabaseID == "" || database.State != StateReady || database.ProviderResourceID == "" {
		return false
	}
	unsettled := false
	for _, role := range roles {
		if role.State == CustomRoleReady {
			continue
		}
		if role.State != CustomRolePending || role.AttemptCount > 0 {
			return false
		}
		unsettled = true
	}
	if !unsettled {
		return false
	}
	clock := func() time.Time { return time.Now().UTC() }
	if err := applyCustomRoleDeclaration(ctx, store, applier, database, roles, customRoleAdoptTimeout(providerTimeout), clock); err != nil {
		slog.WarnContext(ctx, "managed postgres: could not adopt a copy's custom roles before issuing a credential",
			"database", database.ID, "source", database.RestoreSourceDatabaseID, "error", providerErrorCode(err))
		return false
	}
	settled, err := store.ListCustomRoles(ctx, database.AccountID, database.ID)
	return err == nil && !slices.ContainsFunc(settled, func(role CustomRole) bool { return role.State != CustomRoleReady })
}

// CustomRoles returns a custom-role service over the binding service's
// registry and database store (ADR-20261116213000).
func (s *BindingService) CustomRoles() (*CustomRoleService, error) {
	if s == nil {
		return nil, ErrUnavailable
	}
	return NewCustomRoleService(s.registry, s.databases, CustomRoleServiceOptions{ProviderTimeout: s.providerTimeout})
}
