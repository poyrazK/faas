package managedpostgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// Local logins (ADR-20261203140817) are short-lived logins on a developer
// database that apid returns once to `gregale dev --local`, which runs the
// app on the developer's machine. Each one is a read_write and a migration
// login, matching the DATABASE_URL and MIGRATION_DATABASE_URL a developer
// app gets. Nothing secret is stored: the row keeps the identity keys, which
// revocation repeats, and the expiry the reaper enforces.

// LocalLoginState is a local login's lifecycle state.
type LocalLoginState string

const (
	// LocalLoginIssuing is written before the provider is called, so a crash
	// leaves a row the reaper revokes.
	LocalLoginIssuing LocalLoginState = "issuing"
	// LocalLoginOpen logins were returned to the developer.
	LocalLoginOpen LocalLoginState = "open"
	// LocalLoginRevoking logins are waiting for the provider to drop them.
	LocalLoginRevoking LocalLoginState = "revoking"
	// LocalLoginRevoked logins no longer exist at the provider.
	LocalLoginRevoked LocalLoginState = "revoked"
)

// ErrLocalLoginNotDevelopment refuses a local login on a database that is
// not a development-class developer database.
var ErrLocalLoginNotDevelopment = fmt.Errorf("%w: local logins are for development-class databases only", ErrUnsupported)

// LocalLoginLimitError is ErrQuotaExceeded with the app's live logins.
type LocalLoginLimitError struct{ Live, Max int }

func (e LocalLoginLimitError) Error() string {
	return fmt.Sprintf("%v: %d of %d local logins open", ErrQuotaExceeded, e.Live, e.Max)
}

func (e LocalLoginLimitError) Is(target error) bool { return target == ErrQuotaExceeded }

// localLoginIssuingGrace is how long a login may stay issuing before the
// reaper treats its issue as abandoned and revokes what it may have made.
const localLoginIssuingGrace = 10 * time.Minute

// localLoginRetryDelay spaces provider revocation retries.
const localLoginRetryDelay = time.Minute

// LocalLogin is one issued pair of developer-database logins.
type LocalLogin struct {
	ID          string
	AccountID   string
	DatabaseID  string
	AppID       string
	WorkspaceID string
	ActorUserID string
	State       LocalLoginState
	ExpiresAt   time.Time
	RevokedAt   time.Time
	RetryAt     time.Time
	CreatedAt   time.Time
}

// IdentityKey is the provider identity key of the login's access.
func (l LocalLogin) IdentityKey(access CredentialAccess) string {
	sum := sha256.Sum256([]byte(l.ID + "\x00" + string(access)))
	return "gregale-local-" + hex.EncodeToString(sum[:20])
}

// localLoginAccesses are the logins one local login issues, in order.
var localLoginAccesses = []CredentialAccess{CredentialReadWrite, CredentialMigration}

// LocalLoginStore persists local logins.
type LocalLoginStore interface {
	// InsertLocalLogin records an issuing login unless the app already has
	// maxLive unexpired logins that are not revoked; then it reports false.
	// It returns the app's live logins before the insert.
	InsertLocalLogin(ctx context.Context, login LocalLogin, maxLive int) (int, bool, error)
	// ExtendAppLocalLogins moves the expiry of an app's live logins to
	// leaseEnd, at most maxTTL after each login was created.
	ExtendAppLocalLogins(ctx context.Context, accountID, appID string, leaseEnd, now time.Time, maxTTL time.Duration) error
	// OpenLocalLogin moves an issuing login to open.
	OpenLocalLogin(ctx context.Context, id string) error
	GetLocalLogin(ctx context.Context, accountID, id string) (LocalLogin, error)
	// RequestLocalLoginRevoke moves an issuing or open login to revoking and
	// returns it; a revoked one is returned unchanged.
	RequestLocalLoginRevoke(ctx context.Context, accountID, id string, now time.Time) (LocalLogin, error)
	// RequestAppLocalLoginRevokes moves every live login of an app to revoking.
	RequestAppLocalLoginRevokes(ctx context.Context, accountID, appID string, now time.Time) error
	MarkLocalLoginRevoked(ctx context.Context, id string, now time.Time) error
	// DueLocalLogins lists logins to revoke now: revoking ones, expired open
	// ones and issuing ones older than issuingBefore.
	DueLocalLogins(ctx context.Context, now, issuingBefore time.Time, limit int) ([]LocalLogin, error)
	RetryLocalLogin(ctx context.Context, id string, at time.Time) error
}

// LocalLoginService issues, revokes and reaps local logins.
type LocalLoginService struct {
	registry        *Registry
	databases       Store
	logins          LocalLoginStore
	providerTimeout time.Duration
	now             func() time.Time
	newID           func() string
	log             *slog.Logger
}

// LocalLoginServiceOptions configures a LocalLoginService.
type LocalLoginServiceOptions struct {
	ProviderTimeout time.Duration
	Now             func() time.Time
	NewID           func() string
	Log             *slog.Logger
}

// NewLocalLoginService builds the service on the provider registry.
func NewLocalLoginService(registry *Registry, databases Store, logins LocalLoginStore, opts LocalLoginServiceOptions) (*LocalLoginService, error) {
	if registry == nil || databases == nil || logins == nil || opts.NewID == nil {
		return nil, ErrInvalid
	}
	if opts.ProviderTimeout <= 0 {
		opts.ProviderTimeout = 30 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &LocalLoginService{registry: registry, databases: databases, logins: logins, providerTimeout: opts.ProviderTimeout,
		now: opts.Now, newID: opts.NewID, log: opts.Log}, nil
}

// IssueLocalLoginRequest asks for one local login.
type IssueLocalLoginRequest struct {
	AccountID   string
	DatabaseID  string
	AppID       string
	WorkspaceID string
	ActorUserID string
	ExpiresAt   time.Time
	// MaxLive is the app's limit of live local logins.
	MaxLive int
}

// IssuedLocalLogin is an issued login with its credentials, which are
// returned once and never stored.
type IssuedLocalLogin struct {
	Login     LocalLogin
	ReadWrite CredentialMaterial
	Migration CredentialMaterial
}

// Issue creates a local login on a developer database. Only a ready
// development-class database qualifies (ErrUnsupported otherwise); a full
// app is ErrQuotaExceeded.
func (s *LocalLoginService) Issue(ctx context.Context, request IssueLocalLoginRequest) (IssuedLocalLogin, error) {
	now := s.now().UTC()
	if request.AccountID == "" || request.DatabaseID == "" || request.AppID == "" || request.WorkspaceID == "" ||
		request.MaxLive <= 0 || !request.ExpiresAt.After(now) {
		return IssuedLocalLogin{}, ErrInvalid
	}
	database, err := s.databases.Get(ctx, request.AccountID, request.DatabaseID)
	if err != nil {
		return IssuedLocalLogin{}, err
	}
	if database.Spec.Class != ClassDevelopment {
		return IssuedLocalLogin{}, ErrLocalLoginNotDevelopment
	}
	if database.State != StateReady || database.ProviderResourceID == "" {
		return IssuedLocalLogin{}, ErrConflict
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return IssuedLocalLogin{}, ErrUnavailable
	}
	for _, access := range localLoginAccesses {
		if err := backend.SupportsBindingAccess(database.Spec, access); err != nil {
			return IssuedLocalLogin{}, err
		}
	}
	login := LocalLogin{ID: s.newID(), AccountID: request.AccountID, DatabaseID: request.DatabaseID, AppID: request.AppID,
		WorkspaceID: request.WorkspaceID, ActorUserID: request.ActorUserID, State: LocalLoginIssuing,
		ExpiresAt: request.ExpiresAt.UTC(), RetryAt: now, CreatedAt: now}
	live, inserted, err := s.logins.InsertLocalLogin(ctx, login, request.MaxLive)
	if err != nil {
		return IssuedLocalLogin{}, err
	}
	if !inserted {
		return IssuedLocalLogin{}, LocalLoginLimitError{Live: live, Max: request.MaxLive}
	}
	issued := IssuedLocalLogin{Login: login}
	for _, access := range localLoginAccesses {
		material, err := s.issueOne(ctx, backend, database, login, access)
		if err != nil {
			// Whatever the provider made is dropped by the reaper.
			if _, markErr := s.logins.RequestLocalLoginRevoke(context.WithoutCancel(ctx), login.AccountID, login.ID, now); markErr != nil {
				s.log.Warn("managed postgres: mark failed local login for revocation", "local_login_id", login.ID, "err", markErr)
			}
			return IssuedLocalLogin{}, err
		}
		if access == CredentialReadWrite {
			issued.ReadWrite = material
		} else {
			issued.Migration = material
		}
	}
	if err := s.logins.OpenLocalLogin(ctx, login.ID); err != nil {
		return IssuedLocalLogin{}, err
	}
	issued.Login.State = LocalLoginOpen
	return issued, nil
}

func (s *LocalLoginService) issueOne(ctx context.Context, backend Backend, database Database, login LocalLogin, access CredentialAccess) (CredentialMaterial, error) {
	request := localLoginCredentialRequest(database, login, access)
	var err error
	if request.CustomRoles, request.CustomRoleDefault, err = customRoleGrants(ctx, s.databases, backend, database, access, s.providerTimeout); err != nil {
		return CredentialMaterial{}, ErrUnavailable
	}
	providerCtx, cancel := context.WithTimeout(ctx, s.providerTimeout)
	defer cancel()
	material, err := backend.Provider.IssueCredentials(providerCtx, request)
	if err != nil {
		return CredentialMaterial{}, normalizeProviderError(err)
	}
	if err := material.Validate(); err != nil {
		return CredentialMaterial{}, err
	}
	return material, nil
}

func localLoginCredentialRequest(database Database, login LocalLogin, access CredentialAccess) CredentialRequest {
	key := login.IdentityKey(access)
	return CredentialRequest{ProviderResourceID: databaseDataResource(database), IdentityKey: key, Access: access,
		IdempotencyKey: "credentials-" + key}
}

// Revoke drops a local login now; if the provider fails, the reaper retries.
func (s *LocalLoginService) Revoke(ctx context.Context, accountID, id string) (LocalLogin, error) {
	login, err := s.logins.RequestLocalLoginRevoke(ctx, accountID, id, s.now().UTC())
	if err != nil || login.State == LocalLoginRevoked {
		return login, err
	}
	return s.revokeNow(ctx, login), nil
}

// RevokeSessionLogin revokes a login only when it belongs to appID, so one
// developer session cannot drop another's login; another app's login is
// ErrNotFound and is left untouched.
func (s *LocalLoginService) RevokeSessionLogin(ctx context.Context, accountID, appID, id string) (LocalLogin, error) {
	login, err := s.logins.GetLocalLogin(ctx, accountID, id)
	if err != nil {
		return LocalLogin{}, err
	}
	if login.AppID != appID {
		return LocalLogin{}, ErrNotFound
	}
	return s.Revoke(ctx, accountID, id)
}

// ExtendForApp moves an app's live logins to its renewed lease end, at
// most maxTTL after each was issued.
func (s *LocalLoginService) ExtendForApp(ctx context.Context, accountID, appID string, leaseEnd time.Time, maxTTL time.Duration) error {
	return s.logins.ExtendAppLocalLogins(ctx, accountID, appID, leaseEnd.UTC(), s.now().UTC(), maxTTL)
}

// RevokeForApp marks every live local login of an app for revocation, as
// when its developer session is destroyed; the reaper drops them.
func (s *LocalLoginService) RevokeForApp(ctx context.Context, accountID, appID string) error {
	return s.logins.RequestAppLocalLoginRevokes(ctx, accountID, appID, s.now().UTC())
}

// Reap revokes due local logins and reports how many it revoked.
func (s *LocalLoginService) Reap(ctx context.Context, limit int) (int, error) {
	now := s.now().UTC()
	due, err := s.logins.DueLocalLogins(ctx, now, now.Add(-localLoginIssuingGrace), limit)
	if err != nil {
		return 0, err
	}
	revoked := 0
	for _, login := range due {
		if s.revokeNow(ctx, login).State == LocalLoginRevoked {
			revoked++
		}
	}
	return revoked, nil
}

// revokeNow drops both provider logins and marks the row revoked, or
// schedules a retry.
func (s *LocalLoginService) revokeNow(ctx context.Context, login LocalLogin) LocalLogin {
	now := s.now().UTC()
	if err := s.revokeAtProvider(ctx, login); err != nil {
		s.log.Warn("managed postgres: revoke local login", "local_login_id", login.ID, "err", err)
		if retryErr := s.logins.RetryLocalLogin(ctx, login.ID, now.Add(localLoginRetryDelay)); retryErr != nil {
			s.log.Warn("managed postgres: schedule local login retry", "local_login_id", login.ID, "err", retryErr)
		}
		return login
	}
	if err := s.logins.MarkLocalLoginRevoked(ctx, login.ID, now); err != nil {
		s.log.Warn("managed postgres: mark local login revoked", "local_login_id", login.ID, "err", err)
		return login
	}
	login.State, login.RevokedAt = LocalLoginRevoked, now
	return login
}

func (s *LocalLoginService) revokeAtProvider(ctx context.Context, login LocalLogin) error {
	database, err := s.databases.Get(ctx, login.AccountID, login.DatabaseID)
	if errors.Is(err, ErrNotFound) {
		// A deleted database took its logins with it.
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
	for _, access := range localLoginAccesses {
		providerCtx, cancel := context.WithTimeout(ctx, s.providerTimeout)
		err := backend.Provider.RevokeCredentials(providerCtx, localLoginCredentialRequest(database, login, access))
		cancel()
		if err != nil && !errors.Is(err, ErrNotFound) {
			return normalizeProviderError(err)
		}
	}
	return nil
}

// LocalLogins builds the local-login service on this binding service's
// registry and stores, whose binding store also keeps local logins.
func (s *BindingService) LocalLogins(log *slog.Logger) (*LocalLoginService, error) {
	logins, ok := s.bindings.(LocalLoginStore)
	if !ok {
		return nil, ErrUnavailable
	}
	return NewLocalLoginService(s.registry, s.databases, logins, LocalLoginServiceOptions{
		ProviderTimeout: s.providerTimeout, NewID: s.newID, Log: log,
	})
}
