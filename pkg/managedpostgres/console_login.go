package managedpostgres

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// Console logins (ADR-20261204214006 §4, amendment 1). A database task runs
// as one of two fixed logins of its database, never as a binding's. Each task
// gives its login a new password, the task VM's only secret, and the login is
// turned off when the task ends.

const (
	// ConsoleIdentity is the stable identity of every database's write
	// console login: migration access (ADR-461), so its sessions run as the
	// schema owner and the tables it creates belong to the schema owner.
	ConsoleIdentity = "gregale-console"
	// ConsoleReadIdentity is the stable identity of every database's read
	// console login: read_only access, verified as every read-only binding
	// is. It is not AgentQueryIdentity, so turning it off after a task never
	// touches the queries, schema reads and catalog previews apid runs.
	ConsoleReadIdentity = "gregale-console-read"
)

// ConsoleLoginRequest names the console login a database task of one mode
// uses. ProviderResourceID is the database's data resource, as for bindings.
type ConsoleLoginRequest struct {
	ProviderResourceID string
	Mode               api.PostgresTaskSQLMode
}

// Credential is the credential request of the login the mode uses: the
// fixed identity and its access. Unknown modes are ErrInvalid.
func (r ConsoleLoginRequest) Credential() (CredentialRequest, error) {
	identity, access := ConsoleIdentity, CredentialMigration
	switch r.Mode {
	case api.PostgresTaskSQLRead:
		identity, access = ConsoleReadIdentity, CredentialReadOnly
	case api.PostgresTaskSQLWrite:
	default:
		return CredentialRequest{}, ErrInvalid
	}
	if r.ProviderResourceID == "" {
		return CredentialRequest{}, ErrInvalid
	}
	return CredentialRequest{ProviderResourceID: r.ProviderResourceID, IdentityKey: identity, IdempotencyKey: "console-" + identity, Access: access}, nil
}

// ConsoleLoginIssuer is an optional provider capability. A backend without it
// cannot run database tasks.
type ConsoleLoginIssuer interface {
	// IssueConsoleLogin turns the mode's login on, creating it on first use,
	// and gives it a new random password. Every earlier password stops
	// working, including one a previous task held.
	IssueConsoleLogin(context.Context, ConsoleLoginRequest) (CredentialMaterial, error)
	// DisableConsoleLogin turns the mode's login off and ends its sessions.
	// It is idempotent: a login, or a database, that does not exist is
	// already off.
	DisableConsoleLogin(context.Context, ConsoleLoginRequest) error
}

// IssueConsoleLogin issues the console login a database task of the given
// mode runs as. The database must be ready. It returns ErrUnsupported when
// the database's backend cannot issue console logins.
func (s *Service) IssueConsoleLogin(ctx context.Context, database Database, mode api.PostgresTaskSQLMode) (CredentialMaterial, error) {
	if database.State != StateReady || database.ProviderResourceID == "" {
		return CredentialMaterial{}, ErrNotReady
	}
	issuer, request, err := s.consoleLoginIssuer(database, mode)
	if err != nil {
		return CredentialMaterial{}, err
	}
	material, err := issuer.IssueConsoleLogin(ctx, request)
	if err != nil {
		return CredentialMaterial{}, err
	}
	if material.Validate() != nil {
		return CredentialMaterial{}, ErrUnavailable
	}
	return material, nil
}

// DisableConsoleLogin turns off the console login of the given mode, in any
// database state. A database that was never provisioned has no login. It
// returns ErrUnsupported when the backend cannot issue console logins, which
// means it never issued one.
func (s *Service) DisableConsoleLogin(ctx context.Context, database Database, mode api.PostgresTaskSQLMode) error {
	if database.ProviderResourceID == "" {
		if !mode.Valid() {
			return ErrInvalid
		}
		return nil
	}
	issuer, request, err := s.consoleLoginIssuer(database, mode)
	if err != nil {
		return err
	}
	return issuer.DisableConsoleLogin(ctx, request)
}

// SetConsoleLoginSealer sets how IssueSealedConsoleLogin seals a login: the
// way binding credentials are sealed (ADR-20261204214006 §4). apid sets it
// while wiring, before it serves requests.
func (s *Service) SetConsoleLoginSealer(sealer CredentialSealer) { s.consoleLoginSealer = sealer }

// IssueSealedConsoleLogin issues the console login of a database task and
// seals it as the task VM's only secret, a connection URL under
// api.PostgresDatabaseTaskEnvKey. The task stands in for a binding: the
// envelope is bound to the database's account and named after the task. A
// login that was issued but could not be sealed is turned off again, since
// no task would hold its password.
func (s *Service) IssueSealedConsoleLogin(ctx context.Context, database Database, mode api.PostgresTaskSQLMode, taskID string) ([]byte, error) {
	if _, err := uuid.Parse(taskID); err != nil {
		return nil, ErrInvalid
	}
	if s.consoleLoginSealer == nil {
		return nil, ErrUnavailable
	}
	callCtx, cancel := context.WithTimeout(ctx, s.providerTimeout)
	defer cancel()
	material, err := s.IssueConsoleLogin(callCtx, database, mode)
	if err != nil {
		return nil, err
	}
	credential, err := ConsoleLoginRequest{ProviderResourceID: databaseDataResource(database), Mode: mode}.Credential()
	if err != nil {
		return nil, err
	}
	sealed, err := s.consoleLoginSealer.SealCredential(ctx, Binding{
		ID: taskID, AccountID: database.AccountID, DatabaseID: database.ID,
		EnvironmentKey: api.PostgresDatabaseTaskEnvKey, Access: credential.Access, CredentialGeneration: 1,
	}, material)
	if err == nil && len(sealed.Ciphertext) == 0 {
		err = ErrUnavailable
	}
	if err != nil {
		offCtx, offCancel := context.WithTimeout(context.WithoutCancel(ctx), s.providerTimeout)
		defer offCancel()
		if offErr := s.DisableConsoleLogin(offCtx, database, mode); offErr != nil {
			return nil, errors.Join(err, offErr)
		}
		return nil, err
	}
	return sealed.Ciphertext, nil
}

func (s *Service) consoleLoginIssuer(database Database, mode api.PostgresTaskSQLMode) (ConsoleLoginIssuer, ConsoleLoginRequest, error) {
	request := ConsoleLoginRequest{ProviderResourceID: databaseDataResource(database), Mode: mode}
	credential, err := request.Credential()
	if err != nil {
		return nil, request, err
	}
	backend, err := s.registry.Resolve(database.BackendID, database.BackendFingerprint)
	if err != nil {
		return nil, request, err
	}
	issuer, ok := backend.Provider.(ConsoleLoginIssuer)
	if !ok || backend.Capabilities.SupportsCredentialAccess(credential.Access) != nil {
		return nil, request, ErrUnsupported
	}
	return issuer, request, nil
}
