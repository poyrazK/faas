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
	project = "55555555-5555-5555-5555-555555555555"
	stage   = "66666666-6666-6666-6666-666666666666"
	outside = "77777777-7777-7777-7777-777777777777"
)

// open applies the MCP key migration over a minimal apps table, so the
// store runs against the real constraints without the full schema.
func open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := pgtest.Open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `CREATE TABLE apps (id uuid PRIMARY KEY, account_id uuid NOT NULL, project_id uuid, deleted_at timestamptz);
		CREATE TABLE project_environments (id uuid PRIMARY KEY, account_id uuid NOT NULL, project_id uuid NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"20261201193025100_data_api_mcp_keys.sql", "20261205183434100_data_api_mcp_agent_scopes.sql",
		"20261219082323200_data_api_mcp_environment_keys.sql"} {
		raw, err := migrations.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(raw), "-- +goose Down")
		if _, err := pool.Exec(ctx, "BEGIN;\n"+up+"\nCOMMIT;"); err != nil {
			t.Fatalf("apply migration %s: %v", name, err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO apps (id, account_id, project_id, deleted_at) VALUES ($1, $2, $4, NULL), ($3, $2, $4, now())`, app, account, gone, project); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO project_environments (id, account_id, project_id) VALUES ($1, $2, $3), ($4, $2, gen_random_uuid())`,
		stage, account, project, outside); err != nil {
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

// A stage's key and scopes live beside production's and never mix with them
// (ADR-590 amendment 2026-12-18).
func TestStoreKeepsStageKeysApart(t *testing.T) {
	ctx := context.Background()
	prod := dataapimcp.New(open(t))
	staged := prod.Environment(stage)
	if err := prod.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("prod")}); err != nil {
		t.Fatal(err)
	}
	if _, err := staged.Get(ctx, account, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("stage read production's key: %v", err)
	}
	if err := staged.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: other, Name: "bot"}); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("scope without a stage key: %v", err)
	}
	if err := staged.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("stage"), Subject: "s"}); err != nil {
		t.Fatal(err)
	}
	// An environment outside the app's project, or another account, has no key.
	if err := prod.Environment(outside).Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("x")}); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("put in another project's environment: %v", err)
	}
	if err := staged.Put(ctx, other, app, dataapimcp.Key{Sealed: []byte("x")}); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("put for another account: %v", err)
	}
	if err := staged.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: other, Name: "bot", ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	if err := prod.PutAgentScope(ctx, account, app, dataapimcp.AgentScope{ConnectionID: other, Name: "bot"}); err != nil {
		t.Fatalf("same scope name in production: %v", err)
	}
	if err := staged.SetAgentsOnlyListed(ctx, account, app, true); err != nil {
		t.Fatal(err)
	}
	key, err := staged.Get(ctx, account, app)
	if err != nil || string(key.Sealed) != "stage" || key.Subject != "s" || !key.AgentsOnlyListed {
		t.Fatalf("stage key = %+v, %v", key, err)
	}
	if key, err := prod.Get(ctx, account, app); err != nil || string(key.Sealed) != "prod" || key.AgentsOnlyListed {
		t.Fatalf("production key = %+v, %v", key, err)
	}
	if scope, err := staged.AgentScope(ctx, account, app, other); err != nil || !scope.ReadOnly {
		t.Fatalf("stage scope = %+v, %v", scope, err)
	}
	if err := staged.MoveAgentScope(ctx, account, app, other, account); err != nil {
		t.Fatal(err)
	}
	if _, err := prod.AgentScope(ctx, account, app, other); err != nil {
		t.Fatalf("moving the stage scope moved production's: %v", err)
	}
	if err := staged.DeleteAgentScope(ctx, account, app, "bot"); err != nil {
		t.Fatal(err)
	}
	if scopes, err := prod.ListAgentScopes(ctx, account, app); err != nil || len(scopes) != 1 {
		t.Fatalf("production scopes = %+v, %v", scopes, err)
	}
	if err := staged.Delete(ctx, account, app); err != nil {
		t.Fatal(err)
	}
	if _, err := staged.Get(ctx, account, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("stage key after delete: %v", err)
	}
	if _, err := prod.Get(ctx, account, app); err != nil {
		t.Fatalf("deleting the stage key deleted production's: %v", err)
	}
}

func TestMemKeepsStageKeysApart(t *testing.T) {
	ctx := context.Background()
	prod := dataapimcp.NewMem()
	if err := prod.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("prod")}); err != nil {
		t.Fatal(err)
	}
	staged := prod.Environment(stage)
	if _, err := staged.Get(ctx, account, app); !errors.Is(err, dataapimcp.ErrNotFound) {
		t.Fatalf("stage read production's key: %v", err)
	}
	if err := staged.Put(ctx, account, app, dataapimcp.Key{Sealed: []byte("stage")}); err != nil {
		t.Fatal(err)
	}
	if key, err := prod.Environment(stage).Get(ctx, account, app); err != nil || string(key.Sealed) != "stage" {
		t.Fatalf("second view of the stage = %+v, %v", key, err)
	}
	if key, err := prod.Get(ctx, account, app); err != nil || string(key.Sealed) != "prod" {
		t.Fatalf("production key = %+v, %v", key, err)
	}
}
