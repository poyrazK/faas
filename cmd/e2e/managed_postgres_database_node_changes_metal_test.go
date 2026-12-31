//go:build metal

// adr: 1027, 20261112140000
package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	commitwork "github.com/onebox-faas/faas/pkg/commit"
	"github.com/onebox-faas/faas/pkg/e2etest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// checkDbNodeChanges installs table-change capture through the API, reads a
// captured write as the relay with the credential apid sealed, and removes
// the capture. schedd's own relay is not run: it refuses loopback databases.
func checkDbNodeChanges(t *testing.T, h *e2etest.Harness, key string, fleet *agekey.Identity, slug, databaseID, url, migrationURL, proxyAddr string) {
	t.Helper()
	value, err := json.Marshal(platformflags.Definition{Enabled: true, Default: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.NewPgStore(h.Pool).UpsertRuntimeConfig(t.Context(), state.RuntimeConfigUpdate{
		Key: platformflags.ConfigKey(platformflags.PostgresChanges), Scope: state.RuntimeConfigScopeGlobal, DesiredValue: value,
		ApplyMode: state.RuntimeConfigApplyHot, ActorID: uuid.NewString(), Reason: "database node e2e",
	}); err != nil {
		t.Fatal(err)
	}
	dbNodeExec(t, migrationURL, proxyAddr, "CREATE TABLE changes_orders (id int PRIMARY KEY, status text NOT NULL, card text)")
	path := "/v1/apps/" + slug + "/postgres-changes"
	install := func(table string) ([]byte, int) {
		return doReq(t, h, key, http.MethodPut, path, api.PutPostgresChangesRequest{Database: databaseID, QueueName: "order-changes", PollIntervalSeconds: 300,
			Feeds: []api.PostgresChangeFeed{{Name: "orders", Table: table, Columns: []string{"id", "status"}}}})
	}
	started := time.Now()
	raw, status := install("public.missing")
	for deadline := time.Now().Add(30 * time.Second); status == http.StatusForbidden && time.Now().Before(deadline); {
		time.Sleep(250 * time.Millisecond) // apid has not applied the flag yet
		raw, status = install("public.missing")
	}
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "postgres_changes_install_failed") {
		t.Fatalf("install on a missing table = %d %s", status, raw)
	}
	relayLogins := func() string {
		t.Helper()
		return dbNodeQuery(t, migrationURL, proxyAddr, `SELECT count(*)::text FROM pg_roles WHERE rolname LIKE 'gregale\_changes\_%'`)
	}
	if got := relayLogins(); got != "0" {
		t.Fatalf("%s relay logins left after a failed install", got)
	}
	var source api.PostgresChangesResponse
	for _, step := range []string{"install", "redeploy"} {
		raw, status = install("public.changes_orders")
		if status != http.StatusOK || json.Unmarshal(raw, &source) != nil || !source.Managed || !source.Connected || !source.Enabled {
			t.Fatalf("%s = %d %s", step, status, raw)
		}
	}
	dbNodeExec(t, url, proxyAddr, "INSERT INTO changes_orders VALUES (1, 'new', '4242')")

	var sealed []byte
	if err := h.Pool.QueryRow(t.Context(), `SELECT sealed_connection FROM commit_sources WHERE id = $1::uuid`, source.SourceID).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	relayURL, err := commitwork.OpenConnection([]*agekey.Identity{fleet}, source.SourceID, sealed)
	if err != nil {
		t.Fatalf("open the relay's credential: %v", err)
	}
	// The test's proxy certificate is self-signed.
	relayURL = strings.Replace(relayURL, "sslmode=verify-full", "sslmode=require", 1)
	if got := dbNodeQuery(t, relayURL, proxyAddr, "SELECT string_agg(event_type, ',') FROM public.gregale_outbox WHERE accepted_at IS NULL"); got != "database.orders.insert" {
		t.Fatalf("the relay sees events %q", got)
	}
	if raw, status := doReq(t, h, key, http.MethodDelete, path, nil); status >= 300 {
		t.Fatalf("remove = %d %s", status, raw)
	}
	if got := relayLogins(); got != "0" {
		t.Fatalf("%s relay logins left after removal", got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if conn, err := pgx.ConnectConfig(ctx, dbNodeConfig(t, relayURL, proxyAddr)); err == nil {
		_ = conn.Close(ctx)
		t.Fatal("the removed relay login still connects")
	}
	dbNodeExec(t, url, proxyAddr, "UPDATE changes_orders SET status = 'paid'")
	t.Logf("table-change capture installed, read and removed in %v", time.Since(started).Round(time.Millisecond))
}
