// adr: 20261130180000 — data-api history add writes the row history
// migration; history show reads a row's timeline through the MCP data tools.
package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestDataAPIHistorySpecAndMigration(t *testing.T) {
	sql, err := main.DataAPIHistoryMigration("api.orders", "secret,secret,notes", "90d")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"SET LOCAL lock_timeout = '5s';",
		"CREATE SCHEMA IF NOT EXISTS gregale_history;",
		"CREATE POLICY gregale_history_readers ON gregale_history.entries FOR SELECT",
		"CREATE TYPE api.history_entry AS (",
		`rel regclass := '"api"."orders"'::regclass;`,
		`skipped := skipped || '{secret,notes}'::text[];`,
		`VALUES ('api', 'orders', keys, skipped, '90 days'::interval)`,
		"FOR EACH ROW EXECUTE FUNCTION gregale_history.record()",
		`CREATE OR REPLACE FUNCTION "api"."history_orders"(row_key jsonb, max_entries integer DEFAULT 50, before_id bigint DEFAULT NULL)`,
		"SECURITY INVOKER",
		`COMMENT ON FUNCTION "api"."history_orders"(jsonb, integer, bigint) IS '@gregale:rpc';`,
	} {
		if !strings.Contains(sql, want) {
			t.Fatalf("migration lacks %q", want)
		}
	}
	if strings.Contains(sql, "{{schema}}") || strings.Contains(sql, `"history_orders"(row_key jsonb, max_entries integer DEFAULT 50, before_id bigint DEFAULT NULL)
  RETURNS SETOF "api".history_entry LANGUAGE sql STABLE SECURITY DEFINER`) {
		t.Fatal("unrendered placeholder or definer RPC")
	}
	if forever, err := main.DataAPIHistoryMigration("api.orders", "", ""); err != nil || !strings.Contains(forever, "keys, skipped, NULL)") {
		t.Fatalf("no --keep keeps forever: %v", err)
	}
	if hours, err := main.DataAPIHistoryMigration("api.orders", "", "720h"); err != nil || !strings.Contains(hours, "'30 days'::interval") {
		t.Fatalf("--keep 720h: %v", err)
	}
	for _, tc := range []struct{ relation, exclude, keep, want string }{
		{"orders", "", "", "SCHEMA.TABLE"},
		{"api.Orders", "", "", "SCHEMA.TABLE"},
		{"api.gregale_history", "", "", "SCHEMA.TABLE"},
		{"api." + strings.Repeat("t", 56), "", "", "too long"},
		{"api.orders", "Secret", "", "--exclude"},
		{"api.orders", "", "12h", "whole days"},
		{"api.orders", "", "0d", "whole days"},
		{"api.orders", "", "4000d", "whole days"},
	} {
		if _, err := main.DataAPIHistoryMigration(tc.relation, tc.exclude, tc.keep); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%+v: %v, want %q", tc, err, tc.want)
		}
	}
}

func TestDataAPIHistoryShowPrintsATimeline(t *testing.T) {
	var asked api.DataAPIMCPRequest
	enabled := true
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/shop-data/data-api/mcp":
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPSettingsResponse{App: "shop-data", Enabled: enabled, Subject: "support"})
		case "/v1/apps/shop-data/data-api/mcp/read":
			_ = json.NewDecoder(r.Body).Decode(&asked)
			if asked.Function != "history_orders" {
				_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{Status: 404, Body: json.RawMessage(`{"code":"PGRST202"}`)})
				return
			}
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{Status: 200, Body: json.RawMessage(`[
 {"id":3,"op":"update","changed":["status"],"old_values":{"status":"paid"},"new_values":{"status":"shipped"},"truncated":false,"actor_sub":null,"actor_access":"cron","actor_job":"ship","request_id":"req-3","changed_at":"2026-11-30T10:02:00Z","restored_from":1},
 {"id":2,"op":"update","changed":["notes","status"],"truncated":true,"actor_sub":"alice","actor_access":"user","changed_at":"2026-11-30T10:01:00Z"},
 {"id":1,"op":"insert","changed":[],"new_values":{"id":42,"status":"new"},"truncated":false,"actor_sub":"owner","actor_access":"sql","changed_at":"2026-11-30T10:00:00Z"}]`)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := api.NewClient(server.URL, "test-token")
	key := map[string]json.RawMessage{"id": json.RawMessage("42")}

	receipt, err := main.DataAPIHistoryShow(context.Background(), client, "shop-data", "api", "orders", key, 20)
	if err != nil || len(receipt.Entries) != 3 {
		t.Fatalf("%+v %v", receipt, err)
	}
	if asked.Operation != api.DataAPIMCPReadRPC || asked.Schema != "api" || asked.Query != "max_entries=20&row_key=%7B%22id%22%3A42%7D" {
		t.Fatalf("request %+v", asked)
	}
	text := main.DataAPIHistoryText(receipt)
	for _, want := range []string{"History of api.orders id = 42 as support, newest first:",
		"#3  2026-11-30 10:02:00Z  update by job ship (request req-3), restoring #1", `status: "paid" -> "shipped"`,
		"update by user alice", "changed notes, status (values over 64 KiB not kept)",
		"insert by SQL as owner", "+ id: 42", `+ status: "new"`} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}
	if _, err := main.DataAPIHistoryShow(context.Background(), client, "shop-data", "api", "users", key, 20); err == nil || !strings.Contains(err.Error(), "history add api.users") {
		t.Fatalf("no history: %v", err)
	}
	enabled = false
	if _, err := main.DataAPIHistoryShow(context.Background(), client, "shop-data", "api", "orders", key, 20); err == nil || !strings.Contains(err.Error(), "--mcp on") {
		t.Fatalf("MCP off: %v", err)
	}
}

func TestDataAPIHistoryTargetNamesOneThing(t *testing.T) {
	if target, err := main.DataAPIHistoryTarget("#42", "", "", true); err != nil || target.Entry != 42 || !target.AsOf {
		t.Fatalf("%+v %v", target, err)
	}
	for _, tc := range []struct{ entry, request, job string }{
		{"", "", ""}, {"42", "req-1", ""}, {"", "req-1", "cleanup"}, {"x", "", ""}, {"0", "", ""}, {"", "", "Bad-Job"},
	} {
		if _, err := main.DataAPIHistoryTarget(tc.entry, tc.request, tc.job, false); err == nil {
			t.Fatalf("%+v accepted", tc)
		}
	}
	if _, err := main.DataAPIHistoryTarget("", "", "cleanup", true); err == nil || !strings.Contains(err.Error(), "--as-of") {
		t.Fatalf("--as-of without an entry: %v", err)
	}
}

func TestDataAPIHistoryRestoreDryRunsThroughTheWriteRoute(t *testing.T) {
	var asked api.DataAPIMCPRequest
	settings := api.DataAPIMCPSettingsResponse{App: "shop-data", Enabled: true, Subject: "support"}
	answer := `{"applied":false,"dry_run":true,"refused":false,"request_id":"req-3","steps":[
 {"entry_id":7,"table":"api.sessions","row_key":{"id":"old-1"},"action":"insert","before":null,"after":{"id":"old-1","note":"x"},"conflicts":[]}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/apps/shop-data/data-api/mcp":
			_ = json.NewEncoder(w).Encode(settings)
		case "/v1/apps/shop-data/data-api/mcp/write":
			_ = json.NewDecoder(r.Body).Decode(&asked)
			_ = json.NewEncoder(w).Encode(api.DataAPIMCPResponse{Status: 200, Body: json.RawMessage(answer)})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client := api.NewClient(server.URL, "test-token")
	ctx := context.Background()

	receipt, err := main.DataAPIHistoryRestore(ctx, client, "shop-data", "api", main.DataAPIHistoryTargetSpec{Job: "cleanup", DryRun: true})
	if err != nil || len(receipt.Steps) != 1 || receipt.RequestID != "req-3" {
		t.Fatalf("%+v %v", receipt, err)
	}
	if asked.Operation != api.DataAPIMCPWriteRPC || asked.Function != "history_undo_request" || string(asked.Body) != `{"dry_run":true,"force":false,"job":"cleanup"}` {
		t.Fatalf("request %+v %s", asked, asked.Body)
	}
	text := main.DataAPIHistoryRestoreText(receipt)
	for _, want := range []string{"Dry run: nothing changed. The restore would (as support):", `#7 api.sessions id = "old-1": insert the row again`, `+ note: "x"`, "Apply it with --yes."} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}

	answer = `{"applied":false,"dry_run":false,"refused":true,"steps":[{"entry_id":9,"table":"api.orders","row_key":{"id":1},"action":"update","before":{"status":"shipped"},"after":{"status":"new"},"conflicts":["status"]}]}`
	receipt, err = main.DataAPIHistoryRestore(ctx, client, "shop-data", "api", main.DataAPIHistoryTargetSpec{Entry: 9})
	if err != nil || !receipt.Refused || string(asked.Body) != `{"as_of":false,"dry_run":false,"entry_id":9,"force":false}` {
		t.Fatalf("%+v %v %s", receipt, err, asked.Body)
	}
	text = main.DataAPIHistoryRestoreText(receipt)
	for _, want := range []string{"Restore refused", `status: "shipped" -> "new"`, "conflict: changed since: status", "--force restores anyway"} {
		if !strings.Contains(text, want) {
			t.Fatalf("text %q lacks %q", text, want)
		}
	}

	settings.ReadOnly = true
	if _, err := main.DataAPIHistoryRestore(ctx, client, "shop-data", "api", main.DataAPIHistoryTargetSpec{Entry: 9}); err == nil || !strings.Contains(err.Error(), "--mcp on") {
		t.Fatalf("read-only MCP: %v", err)
	}
}
