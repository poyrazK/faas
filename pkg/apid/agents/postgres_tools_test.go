// adr: 20261216175400
package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/state"
)

func pgFixture(t *testing.T) (*agents.CallbackCaller, *agents.Observations, *agents.PostgresBinding, inventoryCall) {
	t.Helper()
	c, o, call := newInventoryCall(t)
	o.PostgresEnabled = true
	b := &agents.PostgresBinding{ID: "orders-db", Name: "orders", BindingID: uuid.NewString(), Access: "migration", EnvKey: "private-env", Generation: 1}
	a := &agents.PostgresAccess{
		Bindings: func(context.Context, state.App) ([]agents.PostgresBinding, error) {
			return []agents.PostgresBinding{*b}, nil
		},
		Schema: func(_ context.Context, id, relation string) (api.ManagedPostgresQueryResponse, error) {
			q := api.ManagedPostgresQueryResponse{DatabaseID: id}
			for _, name := range []string{"kind", "relation", "name", "definition"} {
				q.Columns = append(q.Columns, api.ManagedPostgresQueryColumn{Name: name})
			}
			for _, r := range [][]string{{"schema", "", "public", ""}, {"relation", "orders", "", "r"}, {"column", "orders", "id", "integer (position 1)"}} {
				if relation == "" || r[1] == relation {
					q.Rows = append(q.Rows, []*string{&r[0], &r[1], &r[2], &r[3]})
				}
			}
			q.RowCount = len(q.Rows)
			return q, nil
		},
	}
	a.MigrationSchema = func(ctx context.Context, id string) (api.ManagedPostgresQueryResponse, error) {
		q, err := a.Schema(ctx, id, "")
		kind, relation, empty, oid := "relation_identity", "orders", "", "12345"
		q.Rows = append(q.Rows, []*string{&kind, &relation, &empty, &oid})
		q.RowCount = len(q.Rows)
		return q, err
	}
	c.Postgres = a
	return c, o, b, call
}

func TestAgentPostgresReadBoundaries(t *testing.T) {
	c, o, b, call := pgFixture(t)
	empty := map[string]any{}
	args := map[string]any{"database_id": b.ID}
	query := map[string]any{"database_id": b.ID, "sql": "SELECT 1", "max_rows": 2}
	reject := func(op string, args map[string]any) {
		t.Helper()
		if body := call(op, args); !strings.Contains(body, "unavailable") {
			t.Fatal(op, body)
		}
	}
	o.PostgresEnabled = false
	reject("list_postgres_databases", empty)
	o.PostgresEnabled = true
	reject("get_postgres_schema", map[string]any{"database_id": "other"})
	reject("get_postgres_schema", map[string]any{"database_id": b.ID, "sql": "SELECT 1"})
	reject("query_postgres", query)
	reject("get_postgres_query_insights", map[string]any{"database_id": b.ID, "since_seconds": 86401})
	reject("get_postgres_table_health", map[string]any{"database_id": b.ID, "sort": "invalid"})
	if body := call("list_postgres_databases", empty); !strings.Contains(body, b.ID) || strings.Contains(body, b.BindingID) {
		t.Fatal(body)
	}
	if body := call("get_postgres_schema", args); !strings.Contains(body, "integer") {
		t.Fatal(body)
	}
	count := 0
	c.Postgres.Query = func(_ context.Context, id string, q api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		count++
		if q.SQL != "SELECT 1" || q.MaxRows != 2 {
			t.Fatal(q)
		}
		small, big := "one", strings.Repeat("x", 5000)
		return api.ManagedPostgresQueryResponse{DatabaseID: id, Columns: []api.ManagedPostgresQueryColumn{{Name: "value"}}, Rows: [][]*string{{&small}, {&big}}, RowCount: 2}, nil
	}
	for _, bad := range []any{-1, 0, 11, nil, "2"} {
		invalid := maps.Clone(query)
		invalid["max_rows"] = bad
		reject("query_postgres", invalid)
	}
	var got api.ManagedPostgresQueryResponse
	if body := call("query_postgres", query); json.Unmarshal([]byte(body), &got) != nil || !got.Truncated || got.RowCount != 1 || len(got.Rows) != 1 || *got.Rows[0][0] != "one" || count != 1 {
		t.Fatal(body, count)
	}
	c.Postgres.Query = func(context.Context, string, api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		return api.ManagedPostgresQueryResponse{}, errors.New("private-query-error")
	}
	reject("query_postgres", query)
	schema := c.Postgres.Schema
	c.Postgres.Schema = func(ctx context.Context, id, relation string) (api.ManagedPostgresQueryResponse, error) {
		b.Generation++
		return schema(ctx, id, relation)
	}
	reject("get_postgres_schema", args)
	c.AppID = o.Store.(*evidenceStore).app.ID
	reject("list_postgres_databases", empty)
}

func TestAgentPostgresDiagnostics(t *testing.T) {
	c, _, b, call := pgFixture(t)
	c.Postgres.Insights = func(_ context.Context, id string, window time.Duration) (api.ManagedPostgresQueryInsights, error) {
		if window != time.Hour {
			t.Fatal(window)
		}
		return api.ManagedPostgresQueryInsights{DatabaseID: id, Enabled: true, Queries: []api.ManagedPostgresQueryInsight{
			{QueryID: "second", Calls: 50, TotalExecutionMS: 10}, {QueryID: "first", Calls: 2, TotalExecutionMS: 500},
		}}, nil
	}
	c.Postgres.Health = func(_ context.Context, id, sort string) (api.ManagedPostgresTableHealth, error) {
		if sort != "dead-rows" {
			t.Fatal(sort)
		}
		out := api.ManagedPostgresTableHealth{DatabaseID: id}
		out.Sample = &dbguest.TableHealthSample{Tables: []dbguest.TableHealthRow{{Name: "orders", EstimatedDeadRows: 42}}}
		return out, nil
	}
	body := call("get_postgres_query_insights", map[string]any{"database_id": b.ID})
	var ranked struct {
		Insights api.ManagedPostgresQueryInsights
	}
	if json.Unmarshal([]byte(body), &ranked) != nil || len(ranked.Insights.Queries) != 2 ||
		ranked.Insights.Queries[0].QueryID != "first" || ranked.Insights.Queries[1].QueryID != "second" {
		t.Fatal(body)
	}
	if body = call("get_postgres_table_health", map[string]any{"database_id": b.ID, "sort": "dead-rows"}); !strings.Contains(body, "orders") || !strings.Contains(body, "42") {
		t.Fatal(body)
	}
}

func TestAgentPostgresMigrationApproval(t *testing.T) {
	exercisePostgresApproval(t, nil, nil)
}

func exercisePostgresApproval(t *testing.T, migrationSchema func(context.Context, string) (api.ManagedPostgresQueryResponse, error), apply func([]byte)) {
	t.Helper()
	c, o, b, call := pgFixture(t)
	if migrationSchema != nil {
		c.Postgres.MigrationSchema = migrationSchema
	}
	store := o.Store.(*evidenceStore)
	ctx, owner := t.Context(), callbackAccount
	org, err := store.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	if err != nil {
		t.Fatal(err)
	}
	store.app.OrgID = org.ID
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, owner, hash, "database-agent", []string{api.ScopeAgent, api.ScopeDeployWrite, api.ScopeManagedPostgresManage, api.ScopeDataRead, api.ScopeManagedPostgresRead})
	if err != nil {
		t.Fatal(err)
	}
	c.Production = &agents.ProductionAccess{Store: store, KeyID: key.ID, ReviewURL: func(id string) string { return "/review/" + id }}
	dep := uuid.NewString()
	c.Postgres.Prepare = func(context.Context, state.App, agents.PostgresBinding, []byte) (string, error) { return dep, nil }
	c.Postgres.DispatchAllowed = func(_ context.Context, scope state.HostedApprovalScope) (bool, error) {
		return scope.AccountID == owner && scope.OrgID == org.ID && scope.KeyID == key.ID, nil
	}
	attempts := 0
	c.Postgres.Run = func(_ context.Context, _ state.App, binding agents.PostgresBinding, deployment string, script []byte, current func() bool) (string, string) {
		attempts++
		if !current() || binding != *b || deployment != dep || !strings.Contains(string(script), `ALTER TABLE ONLY public."orders" ADD COLUMN "note" pg_catalog.text;`) {
			t.Fatal("incorrect dispatch", string(script))
		}
		if apply != nil {
			apply(script)
		}
		return "applied", "task"
	}
	args := map[string]any{"database_id": b.ID, "table": "orders", "column": "note", "type": "text"}
	const plan, request = "plan_postgres_migration", "request_postgres_migration"
	reject := func(op string, args map[string]any) {
		t.Helper()
		if body := call(op, args); !strings.Contains(body, "unavailable") {
			t.Fatal(body)
		}
	}
	reject(plan, args)
	o.PostgresMigrations = true
	for name, value := range map[string]string{"sql": "arbitrary", "table": "orders.other", "column": "x\"", "type": "text default 1"} {
		invalid := maps.Clone(args)
		invalid[name] = value
		reject(plan, invalid)
	}
	b.Access = "read_write"
	reject(plan, args)
	b.Access = "migration"
	bad := maps.Clone(args)
	bad["column"] = "id"
	reject(plan, bad)
	invoke := func(op string, args map[string]any) map[string]any {
		t.Helper()
		body := call(op, args)
		var out map[string]any
		if json.Unmarshal([]byte(body), &out) != nil {
			t.Fatal(op, body)
		}
		return out
	}
	preview := invoke(plan, args)
	if preview["status"] != "planned" || preview["requires_approval"] != true {
		t.Fatal(preview)
	}
	args["review_id"] = preview["review_id"]
	proposal := invoke(request, args)
	id, ok := proposal["approval_id"].(string)
	if !ok {
		t.Fatal(proposal)
	}
	args["approval_id"] = id
	if got := invoke(request, args); got["status"] != "pending" || attempts != 0 {
		t.Fatal(got)
	}
	if err := store.DecideAgentApproval(ctx, id, true, owner, ""); err != nil {
		t.Fatal(err)
	}
	changed := maps.Clone(args)
	changed["column"] = "other"
	reject(request, changed)
	b.Generation++
	if got := invoke(request, args); got["status"] != "blocked" || attempts != 0 {
		t.Fatal(got)
	}
	b.Generation--
	if got := invoke(request, args); got["status"] != "applied" || attempts != 1 {
		t.Fatal(got)
	}
	if got := invoke(request, args); got["status"] != "unknown" || attempts != 1 {
		t.Fatal(got)
	}
	delete(args, "approval_id")
	delete(args, "review_id")
	args["column"] = "denied_note"
	preview = invoke(plan, args)
	if preview["status"] != "planned" {
		t.Fatal(preview)
	}
	args["review_id"] = preview["review_id"]
	second := invoke(request, args)
	id, ok = second["approval_id"].(string)
	if !ok {
		t.Fatal(second)
	}
	if err := store.DecideAgentApproval(ctx, id, false, owner, ""); err != nil {
		t.Fatal(err)
	}
	args["approval_id"] = id
	if got := invoke(request, args); got["status"] != api.AgentApprovalDenied || attempts != 1 {
		t.Fatal(got)
	}
}
