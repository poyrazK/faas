package managedpostgres

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestConsoleLoginRequestNamesTheFixedLoginOfEachMode(t *testing.T) {
	for _, tc := range []struct {
		mode     api.PostgresTaskSQLMode
		identity string
		access   CredentialAccess
	}{
		{api.PostgresTaskSQLRead, ConsoleReadIdentity, CredentialReadOnly},
		{api.PostgresTaskSQLWrite, ConsoleIdentity, CredentialMigration},
	} {
		got, err := ConsoleLoginRequest{ProviderResourceID: "provider-database", Mode: tc.mode}.Credential()
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if got.ProviderResourceID != "provider-database" || got.IdentityKey != tc.identity || got.Access != tc.access || got.IdempotencyKey == "" {
			t.Fatalf("%s: credential = %+v", tc.mode, got)
		}
		// apid's own queries, schema reads and catalog previews keep their
		// login whatever a task does to its own.
		if got.IdentityKey == AgentQueryIdentity {
			t.Fatalf("%s: a database task must not use the agent query login", tc.mode)
		}
	}
	for _, request := range []ConsoleLoginRequest{
		{ProviderResourceID: "provider-database", Mode: "admin"},
		{ProviderResourceID: "provider-database"},
		{Mode: api.PostgresTaskSQLWrite},
	} {
		if _, err := request.Credential(); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v: err = %v, want ErrInvalid", request, err)
		}
	}
}

type consoleLoginProvider struct {
	*fakeProvider
	material         CredentialMaterial
	issued, disabled []ConsoleLoginRequest
}

func (p *consoleLoginProvider) IssueConsoleLogin(_ context.Context, request ConsoleLoginRequest) (CredentialMaterial, error) {
	p.issued = append(p.issued, request)
	return p.material, nil
}

func (p *consoleLoginProvider) DisableConsoleLogin(_ context.Context, request ConsoleLoginRequest) error {
	p.disabled = append(p.disabled, request)
	return nil
}

func TestServiceConsoleLoginsUseTheDataResourceAndNeedTheCapability(t *testing.T) {
	capabilities := testCapabilities()
	capabilities.CredentialAccess = append(capabilities.CredentialAccess, CredentialMigration)
	provider := &consoleLoginProvider{fakeProvider: &fakeProvider{capabilities: capabilities}, material: bindingTestMaterial()}
	registry := testRegistry(t, provider, nil)
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	service := testService(t, registry, NewMemoryStore())
	ctx := context.Background()
	db := Database{ID: "database", BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, ProviderResourceID: "provider-database", DataResourceID: "provider-database/branch-1", State: StateReady}

	for _, mode := range []api.PostgresTaskSQLMode{api.PostgresTaskSQLRead, api.PostgresTaskSQLWrite} {
		material, err := service.IssueConsoleLogin(ctx, db, mode)
		if err != nil || material.Password != "secret" {
			t.Fatalf("%s: issue = %v", mode, err)
		}
		if err := service.DisableConsoleLogin(ctx, db, mode); err != nil {
			t.Fatalf("%s: disable = %v", mode, err)
		}
	}
	want := []ConsoleLoginRequest{{ProviderResourceID: "provider-database/branch-1", Mode: api.PostgresTaskSQLRead}, {ProviderResourceID: "provider-database/branch-1", Mode: api.PostgresTaskSQLWrite}}
	if len(provider.issued) != 2 || provider.issued[0] != want[0] || provider.issued[1] != want[1] {
		t.Fatalf("issued = %+v, want the data resource", provider.issued)
	}
	if len(provider.disabled) != 2 || provider.disabled[0] != want[0] || provider.disabled[1] != want[1] {
		t.Fatalf("disabled = %+v, want the data resource", provider.disabled)
	}

	if _, err := service.IssueConsoleLogin(ctx, db, "admin"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown mode: %v", err)
	}
	provider.material.Password = ""
	if _, err := service.IssueConsoleLogin(ctx, db, api.PostgresTaskSQLWrite); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("invalid material: %v", err)
	}
	notReady := db
	notReady.State = StateProvisioning
	if _, err := service.IssueConsoleLogin(ctx, notReady, api.PostgresTaskSQLWrite); !errors.Is(err, ErrNotReady) {
		t.Fatalf("unready database: %v", err)
	}
	// A login is turned off in any state; a database never provisioned has none.
	notReady.State = StateDeleting
	if err := service.DisableConsoleLogin(ctx, notReady, api.PostgresTaskSQLWrite); err != nil {
		t.Fatalf("deleting database: %v", err)
	}
	unprovisioned := Database{ID: "database", BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, State: StateProvisioning}
	before := len(provider.disabled)
	if err := service.DisableConsoleLogin(ctx, unprovisioned, api.PostgresTaskSQLWrite); err != nil || len(provider.disabled) != before {
		t.Fatalf("unprovisioned database: %v, calls %d", err, len(provider.disabled)-before)
	}
}

func TestServiceConsoleLoginsRefuseBackendsWithoutTheCapability(t *testing.T) {
	capabilities := testCapabilities()
	capabilities.CredentialAccess = append(capabilities.CredentialAccess, CredentialMigration)
	ctx := context.Background()
	for name, provider := range map[string]Provider{
		"no issuer": &fakeProvider{capabilities: capabilities},
		// The write login needs migration access, which this backend lacks.
		"no migration access": &consoleLoginProvider{fakeProvider: &fakeProvider{capabilities: testCapabilities()}, material: bindingTestMaterial()},
	} {
		t.Run(name, func(t *testing.T) {
			registry := testRegistry(t, provider, nil)
			backend, err := registry.Default("us-east-1")
			if err != nil {
				t.Fatal(err)
			}
			service := testService(t, registry, NewMemoryStore())
			db := Database{ID: "database", BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, ProviderResourceID: "provider-database", State: StateReady}
			if _, err := service.IssueConsoleLogin(ctx, db, api.PostgresTaskSQLWrite); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("issue: %v, want ErrUnsupported", err)
			}
			if err := service.DisableConsoleLogin(ctx, db, api.PostgresTaskSQLWrite); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("disable: %v, want ErrUnsupported", err)
			}
		})
	}
}

type consoleLoginSealer struct {
	bindings []Binding
	err      error
}

func (s *consoleLoginSealer) SealCredential(_ context.Context, binding Binding, material CredentialMaterial) (SealedCredential, error) {
	s.bindings = append(s.bindings, binding)
	if s.err != nil {
		return SealedCredential{}, s.err
	}
	return SealedCredential{Ciphertext: []byte("sealed:" + material.Password)}, nil
}

// ADR-20261204214006 §4: a task's login is sealed as a binding's credential
// is, with the task in the binding's place, and a login that cannot be
// sealed is turned off again.
func TestServiceIssueSealedConsoleLoginSealsForTheTask(t *testing.T) {
	capabilities := testCapabilities()
	capabilities.CredentialAccess = append(capabilities.CredentialAccess, CredentialMigration)
	provider := &consoleLoginProvider{fakeProvider: &fakeProvider{capabilities: capabilities}, material: bindingTestMaterial()}
	registry := testRegistry(t, provider, nil)
	backend, err := registry.Default("us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	service := testService(t, registry, NewMemoryStore())
	ctx := context.Background()
	db := Database{ID: "database", AccountID: "account", BackendID: backend.ID, BackendFingerprint: backend.Fingerprint, ProviderResourceID: "provider-database", State: StateReady}
	const taskID = "6f1d2c3b-4a59-4e6f-8a7b-9c0d1e2f3a4b"

	if _, err := service.IssueSealedConsoleLogin(ctx, db, api.PostgresTaskSQLWrite, taskID); !errors.Is(err, ErrUnavailable) || len(provider.issued) != 0 {
		t.Fatalf("no sealer: err = %v, issued %d, want ErrUnavailable before any login", err, len(provider.issued))
	}
	sealer := &consoleLoginSealer{}
	service.SetConsoleLoginSealer(sealer)
	if _, err := service.IssueSealedConsoleLogin(ctx, db, api.PostgresTaskSQLWrite, "not-a-task"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("malformed task id: %v", err)
	}

	sealed, err := service.IssueSealedConsoleLogin(ctx, db, api.PostgresTaskSQLWrite, taskID)
	if err != nil || string(sealed) != "sealed:secret" {
		t.Fatalf("issue = %q, %v", sealed, err)
	}
	want := Binding{ID: taskID, AccountID: "account", DatabaseID: "database", EnvironmentKey: api.PostgresDatabaseTaskEnvKey, Access: CredentialMigration, CredentialGeneration: 1}
	if len(sealer.bindings) != 1 || sealer.bindings[0] != want {
		t.Fatalf("sealed as %+v, want %+v", sealer.bindings, want)
	}
	if len(provider.disabled) != 0 {
		t.Fatalf("a sealed login was turned off: %+v", provider.disabled)
	}

	sealer.err = ErrUnavailable
	if _, err := service.IssueSealedConsoleLogin(ctx, db, api.PostgresTaskSQLRead, taskID); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("seal failure: %v", err)
	}
	if len(provider.disabled) != 1 || provider.disabled[0].Mode != api.PostgresTaskSQLRead {
		t.Fatalf("disabled = %+v, want the read login turned off again", provider.disabled)
	}
}
