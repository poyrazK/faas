package neon

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestSQLConsoleLoginTurnsOnWithANewPasswordAndOff(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	provider := &Provider{organizationID: "test-org", databaseName: f.config.Database}
	resource := "test-" + uuid.NewString()
	consoleRole := func(mode api.PostgresTaskSQLMode) credentialRole {
		credential, err := managedpostgres.ConsoleLoginRequest{ProviderResourceID: resource, Mode: mode}.Credential()
		if err != nil {
			t.Fatal(err)
		}
		role := provider.credentialRole(credential)
		f.extraRoles = append(f.extraRoles, role.name)
		return role
	}
	write, read := consoleRole(api.PostgresTaskSQLWrite), consoleRole(api.PostgresTaskSQLRead)
	f.extraRoles = append(f.extraRoles, write.schemaOwner)
	login := func(role credentialRole, password string) *pgx.Conn {
		t.Helper()
		config := f.config.Copy()
		config.User, config.Password = role.name, password
		conn, err := pgx.ConnectConfig(ctx, config)
		if err != nil {
			t.Fatalf("%s cannot log in: %v", role.name, err)
		}
		t.Cleanup(func() { _ = conn.Close(context.WithoutCancel(ctx)) })
		return conn
	}
	state := func(role credentialRole) (bool, string) {
		t.Helper()
		var canLogin bool
		var verifier string
		if err := f.admin.QueryRow(ctx, `SELECT rolcanlogin, COALESCE(rolpassword, '') FROM pg_authid WHERE rolname=$1`, role.name).Scan(&canLogin, &verifier); err != nil {
			t.Fatal(err)
		}
		return canLogin, verifier
	}

	first, err := f.manager.IssueConsole(ctx, f.material, write)
	if err != nil {
		t.Fatal(err)
	}
	on, firstVerifier := state(write)
	if !on || firstVerifier == "" {
		t.Fatal("a new console login must be on with a password")
	}
	writer := login(write, first)
	executeSQL(t, writer, `CREATE TABLE public.console_notes (id int PRIMARY KEY, body text)`)
	executeSQL(t, writer, `INSERT INTO public.console_notes VALUES (1, 'one')`)
	// Tables the write login creates belong to the schema owner, so an app
	// bound later migrates them as its own.
	var owner string
	if err := f.admin.QueryRow(ctx, `SELECT tableowner FROM pg_tables WHERE schemaname='public' AND tablename='console_notes'`).Scan(&owner); err != nil || owner != write.schemaOwner {
		t.Fatalf("table owner = %q, want the schema owner %q: %v", owner, write.schemaOwner, err)
	}

	readPassword, err := f.manager.IssueConsole(ctx, f.material, read)
	if err != nil {
		t.Fatal(err)
	}
	reader := login(read, readPassword)
	var count int
	if err := reader.QueryRow(ctx, `SELECT count(*) FROM public.console_notes`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("read login cannot read: %v", err)
	}
	deniedSQL(t, reader, `INSERT INTO public.console_notes VALUES (2, 'two')`)

	// Turning the write login off ends its open session; the read login is
	// another role and keeps working.
	if err := f.manager.DisableConsole(ctx, f.material, write); err != nil {
		t.Fatal(err)
	}
	if on, _ := state(write); on {
		t.Fatal("console login still on after disable")
	}
	if _, err := writer.Exec(ctx, "SELECT 1"); err == nil {
		t.Fatal("console session survived disable")
	}
	if err := reader.QueryRow(ctx, `SELECT count(*) FROM public.console_notes`).Scan(&count); err != nil {
		t.Fatalf("disabling the write login touched the read login: %v", err)
	}
	if err := f.manager.DisableConsole(ctx, f.material, write); err != nil {
		t.Fatalf("disable must be idempotent: %v", err)
	}

	// The next task turns the same login on with a new password.
	second, err := f.manager.IssueConsole(ctx, f.material, write)
	if err != nil {
		t.Fatal(err)
	}
	on, secondVerifier := state(write)
	if !on || second == first || secondVerifier == firstVerifier {
		t.Fatal("re-issue must turn the login on with a new password")
	}
	writer = login(write, second)
	executeSQL(t, writer, `INSERT INTO public.console_notes VALUES (2, 'two')`)

	absent := write
	absent.name += "_absent"
	if err := f.manager.DisableConsole(ctx, f.material, absent); err != nil {
		t.Fatalf("an absent login is already off: %v", err)
	}
	foreign := write
	foreign.marker = "gregale:credential:v1:other:migration"
	if _, err := f.manager.IssueConsole(ctx, f.material, foreign); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("issue over a foreign role: %v, want ErrConflict", err)
	}
	if err := f.manager.DisableConsole(ctx, f.material, foreign); !errors.Is(err, managedpostgres.ErrConflict) {
		t.Fatalf("disable of a foreign role: %v, want ErrConflict", err)
	}
}

func TestConsoleLoginReturnsTheNewPasswordAndKeepsAgentQueryApart(t *testing.T) {
	missing := false
	provider := testProvider(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/branches") && missing:
			w.WriteHeader(http.StatusNotFound)
		case strings.HasSuffix(r.URL.Path, "/branches"):
			writeResponse(t, w, http.StatusOK, map[string]any{"branches": []map[string]any{{"id": "br-main-123", "default": true}}})
		case strings.HasSuffix(r.URL.Path, "/connection_uri"):
			host := "direct.db.example"
			if r.URL.Query().Get("pooled") == "true" {
				host = "pooler.db.example"
			}
			// Neon's recorded password, which the console login must not use.
			uri := "postgres://" + url.UserPassword(r.URL.Query().Get("role_name"), "recorded-password").String() + "@" + host + ":5432/gregale?sslmode=require"
			writeResponse(t, w, http.StatusOK, map[string]any{"uri": uri})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	roles := provider.roles.(*fakeCredentialRoles)
	ctx := context.Background()
	agent := provider.credentialRole(managedpostgres.CredentialRequest{ProviderResourceID: "quiet-river-123", IdentityKey: managedpostgres.AgentQueryIdentity, Access: managedpostgres.CredentialReadOnly})

	write, err := provider.IssueConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: api.PostgresTaskSQLWrite})
	if err != nil {
		t.Fatal(err)
	}
	if write.Password != "Ga!console" || !strings.HasPrefix(write.Username, "gregale_mig_") || len(write.Endpoints) != 1 || write.Endpoints[0].Role != managedpostgres.EndpointDirect {
		t.Fatalf("write login = %s with %d endpoints", write.Username, len(write.Endpoints))
	}
	read, err := provider.IssueConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: api.PostgresTaskSQLRead})
	if err != nil {
		t.Fatal(err)
	}
	if read.Password != "Ga!console" || !strings.HasPrefix(read.Username, "gregale_ro_") || read.Username == agent.name {
		t.Fatalf("read login = %s, agent query login = %s", read.Username, agent.name)
	}
	if err := provider.DisableConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: api.PostgresTaskSQLRead}); err != nil || roles.revokes != 1 {
		t.Fatalf("disable: %v, calls %d", err, roles.revokes)
	}
	missing = true
	if err := provider.DisableConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: api.PostgresTaskSQLRead}); err != nil || roles.revokes != 1 {
		t.Fatalf("disable on a deleted project: %v, calls %d", err, roles.revokes)
	}
	missing = false

	roles.err = errors.New("private-password")
	material, err := provider.IssueConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: api.PostgresTaskSQLWrite})
	if err == nil || strings.Contains(err.Error(), "private-password") || material.Password != "" {
		t.Fatalf("unsafe failure: %v", err)
	}
	if _, err := provider.IssueConsoleLogin(ctx, managedpostgres.ConsoleLoginRequest{ProviderResourceID: "quiet-river-123", Mode: "admin"}); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("unknown mode: %v", err)
	}
}
