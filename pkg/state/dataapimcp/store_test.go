package dataapimcp_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state/dataapimcp"
)

const (
	account = "11111111-1111-1111-1111-111111111111"
	other   = "22222222-2222-2222-2222-222222222222"
	app     = "33333333-3333-3333-3333-333333333333"
	gone    = "44444444-4444-4444-4444-444444444444"
)

// open applies the MCP key migration over a minimal apps table, so the
// store runs against the real constraints without the full schema.
func open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, deleted_at timestamptz)`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261201193025100_data_api_mcp_keys.sql", "20261205183434100_data_api_mcp_agent_scopes.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, "BEGIN;\n"+up+"\nCOMMIT;"); err != nil {
			t.Fatalf("apply migration %s: %v", name, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, deleted_at) VALUES ($1, $2, NULL), ($3, $2, now())`, app, account, gone); err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestStoreKeepsOneKeyPerLiveApp(t *testing.T) {
	ctx := context.Background()
	store := dataapimcp.New(open(t))
	if _, err := store.Get(ctx, account, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("empty store: %v", err)
	}
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("one"), Subject: "agent"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("two"), ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	key, err := store.Get(ctx, account, app)
	if err != nil || string(key.Sealed) != "two" || key.Subject != "" || !key.ReadOnly || key.UpdatedAt.IsZero() {
		t.Fatalf("replaced key = %+v, %v", key, err)
	}
	// Another account, or a deleted app, never reaches the key.
	if _, err := store.Get(ctx, other, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("other account read the key: %v", err)
	}
	for _, target := range [][2]string{{other, app}, {account, gone}} {
		if err := store.Put(ctx, target[0], target[1], dataapimcp.Key{Sealed: []byte("x")}); !errors.Is(err, dataapimcp.ErrNotFound) {
			t.Fatalf("put for %v: %v", target, err)
		}
	}
	if err := store.Delete(ctx, other, app); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, account, app); err != nil {
		t.Fatalf("another account deleted the key: %v", err)
	}
	if err := store.Delete(ctx, account, app); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, account, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("deleted key: %v", err)
	}
}

func TestMigrationRefusesMultiLineSubjects(t *testing.T) {
	ctx := context.Background()
	store := dataapimcp.New(open(t))
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("k"), Subject: "a\nb"}); err == nil {
		t.Fatal("multi-line subject stored")
	}
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte{}}); err == nil {
		t.Fatal("empty sealed key stored")
	}
}

// Agent scopes (ADR-20261205134954) live beside the key: one per connection,
// names unique per API, at most DataAPIMCPAgentScopesMax, gone with the key.
func TestStoreKeepsAgentScopesWithTheKey(t *testing.T) {
	ctx := context.Background()
	store := dataapimcp.New(open(t))
	const first, second = "55555555-5555-5555-5555-555555555555", "66666666-6666-6666-6666-666666666666"
	bot := dataapimcp.AgentScope{ConnectionID: first, Name: "support-bot", Relations: []string{"api.orders"}, Subject: "svc_support", ReadOnly: true}
	if err := store.PutAgentScope(ctx, account, app, bot); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("scope without the tools on: %v", err)
	}
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("k")}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutAgentScope(ctx, account, app, bot); err != nil {
		t.Fatal(err)
	}
	if err := store.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: second, Name: "support-bot"}); !errors.Is(err, dataapimcp.ErrAgentNameTaken) {
		t.Fatalf("second connection under a taken name: %v", err)
	}
	bot.Functions = []string{"api.refund_order"}
	if err := store.PutAgentScope(ctx, account, app, bot); err != nil {
		t.Fatalf("replacing a connection's scope: %v", err)
	}
	got, err := store.AgentScope(ctx, account, app, first)
	if err != nil || got.Name != "support-bot" || len(got.Relations) != 1 || len(got.Functions) != 1 || got.Subject != "svc_support" || !got.ReadOnly {
		t.Fatalf("scope = %+v, %v", got, err)
	}
	if _, err := store.AgentScope(ctx, other, app, first); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("another account read the scope: %v", err)
	}
	// A rotated key takes its predecessor's scope, never another's account's
	// and never onto a key that has a scope.
	const rotated = "88888888-8888-8888-8888-888888888888"
	if err := store.MoveAgentScope(ctx, other, app, first, rotated); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("another account moved the scope: %v", err)
	}
	if err := store.MoveAgentScope(ctx, account, app, first, rotated); err != nil {
		t.Fatal(err)
	}
	if got, err := store.AgentScope(ctx, account, app, rotated); err != nil || got.Name != "support-bot" {
		t.Fatalf("moved scope = %+v, %v", got, err)
	}
	if err := store.MoveAgentScope(ctx, account, app, rotated, first); err != nil {
		t.Fatal(err)
	}
	if err := store.SetAgentsOnlyListed(ctx, account, app, true); err != nil {
		t.Fatal(err)
	}
	// Turning the tools on again replaces the key but keeps the mode.
	if err := store.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("k2")}); err != nil {
		t.Fatal(err)
	}
	if key, err := store.Get(ctx, account, app); err != nil || !key.AgentsOnlyListed {
		t.Fatalf("mode after re-enable = %+v, %v", key, err)
	}
	for i := range api.DataAPIMCPAgentScopesMax - 1 {
		id := fmt.Sprintf("77777777-7777-7777-7777-%012d", i)
		if err := store.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: id, Name: fmt.Sprintf("agent-%d", i)}); err != nil {
			t.Fatalf("scope %d: %v", i, err)
		}
	}
	if err := store.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: second, Name: "one-too-many"}); !errors.Is(err, dataapimcp.ErrTooManyAgentScopes) {
		t.Fatalf("scope over the cap: %v", err)
	}
	if err := store.DeleteAgentScope(ctx, account, app, "support-bot"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteAgentScope(ctx, account, app, "support-bot"); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("deleting twice: %v", err)
	}
	if err := store.Delete(ctx, account, app); err != nil {
		t.Fatal(err)
	}
	if scopes, err := store.ListAgentScopes(ctx, account, app); err != nil || len(scopes) != 0 {
		t.Fatalf("scopes after --mcp off = %d, %v", len(scopes), err)
	}
}
