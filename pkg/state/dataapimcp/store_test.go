package dataapimcp_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/migrations"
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
	raw, err := migrations.FS.ReadFile("20261129150000100_data_api_mcp_keys.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(raw), "-- +goose Down")
	if _, err := pool.Exec(ctx, up); err != nil {
		t.Fatalf("apply migration: %v", err)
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
