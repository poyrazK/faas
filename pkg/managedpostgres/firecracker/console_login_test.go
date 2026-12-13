package firecracker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestConsoleLoginGetsANewPasswordEachTaskAndTurnsOff(t *testing.T) {
	p, sched, verifiers := newTestProvider(t)
	ctx := context.Background()
	if _, err := p.Provision(ctx, managedpostgres.ProvisionRequest{ResourceID: testDatabaseID, Spec: devSpec()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode     api.PostgresTaskSQLMode
		identity string
		access   managedpostgres.CredentialAccess
	}{
		{api.PostgresTaskSQLRead, managedpostgres.ConsoleReadIdentity, managedpostgres.CredentialReadOnly},
		{api.PostgresTaskSQLWrite, managedpostgres.ConsoleIdentity, managedpostgres.CredentialMigration},
	} {
		request := managedpostgres.ConsoleLoginRequest{ProviderResourceID: testDatabaseID, Mode: tc.mode}
		first, err := p.IssueConsoleLogin(ctx, request)
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if first.Username != credentialRoleName(testDatabaseID, tc.identity, tc.access) || first.Validate() != nil {
			t.Fatalf("%s: login = %s, want the fixed console role", tc.mode, first.Username)
		}
		batch := sched.lastAdmin()
		if strings.Contains(batch, first.Password) || !strings.Contains(batch, "WITH LOGIN PASSWORD") {
			t.Fatalf("%s: issue batch must turn the login on with a verifier only", tc.mode)
		}
		if marker := "gregale:credential:v1:" + credentialScope(testDatabaseID, "gregale") + ":" + string(tc.access); !strings.Contains(batch, marker) {
			t.Fatalf("%s: role not marked %s", tc.mode, marker)
		}

		// A second task gets the same login with a new password; pgproxyd
		// refuses the first one from then on.
		second, err := p.IssueConsoleLogin(ctx, request)
		if err != nil || second.Username != first.Username || second.Password == first.Password {
			t.Fatalf("%s: re-issue must keep the login and change the password: %v", tc.mode, err)
		}
		v, ok := verifiers.get(testDatabaseID, second.Username)
		if !ok || !passwordMatches(t, v, second.Password) || passwordMatches(t, v, first.Password) {
			t.Fatalf("%s: published verifier must match only the newest password", tc.mode)
		}

		if err := p.DisableConsoleLogin(ctx, request); err != nil {
			t.Fatalf("%s: disable: %v", tc.mode, err)
		}
		if _, ok := verifiers.get(testDatabaseID, second.Username); ok {
			t.Fatalf("%s: verifier still published after disable", tc.mode)
		}
		if batch := sched.lastAdmin(); !strings.Contains(batch, "ALTER ROLE "+second.Username+" NOLOGIN") || !strings.Contains(batch, "pg_terminate_backend") {
			t.Fatalf("%s: disable batch = %q", tc.mode, batch)
		}
		third, err := p.IssueConsoleLogin(ctx, request)
		if err != nil || third.Username != first.Username {
			t.Fatalf("%s: a disabled login must turn on again: %v", tc.mode, err)
		}
	}
	if _, err := p.IssueConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: testDatabaseID, Mode: "admin"}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("unknown mode: %v", err)
	}
	if err := p.DisableConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "", Mode: api.PostgresTaskSQLWrite}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("missing database: %v", err)
	}
	// A deleted database has no login to turn off.
	if err := p.DisableConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "deleted-database", Mode: api.PostgresTaskSQLWrite}); err != nil {
		t.Fatalf("deleted database: %v", err)
	}
}
