// adr: 20261217102300
package agents_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestAgentPostgresExport(t *testing.T) {
	f, sb := newArtifactFixture(t)
	_, _, caller, token := setupArtifactStorage(t, f, eventEndpoint, "worker")
	o := f.h.Observations
	o.PostgresEnabled = true
	b := agents.PostgresBinding{ID: "orders-db", BindingID: uuid.NewString(), Generation: 1}
	caller.Postgres = &agents.PostgresAccess{Bindings: func(context.Context, state.App) ([]agents.PostgresBinding, error) {
		return []agents.PostgresBinding{b}, nil
	}}
	args := map[string]any{"database_id": b.ID, "sql": "SELECT customer, note FROM public.orders"}
	invoke := func(id string, a map[string]any) int {
		t.Helper()
		inv := invocation(token, "worker", id, a)
		inv["operation"] = "gregale_export_postgres_query"
		return f.invokeAs(t, inv, caller)
	}
	expectUnavailable := func(a map[string]any) {
		t.Helper()
		n := len(f.inbox.messages)
		if code := invoke(uuid.NewString(), a); code != 200 || len(f.inbox.messages) != n+1 ||
			!strings.Contains(resultText(t, f.inbox.messages[n]), "unavailable") {
			t.Fatalf("expected an unavailable result, got HTTP %d", code)
		}
	}
	expectUnavailable(args)
	o.PostgresExports = true
	expectUnavailable(args) // No query capability without the data scope.
	queries := 0
	rotate := false
	const note = "private, \"quoted\"\nline"
	caller.Postgres.Query = func(_ context.Context, db string, req api.ManagedPostgresQueryRequest) (api.ManagedPostgresQueryResponse, error) {
		queries++
		if db != b.ID || req.SQL != args["sql"] || req.MaxRows != 100 {
			t.Fatal(db, req)
		}
		if rotate {
			b.Generation++
		}
		name := note
		q := api.ManagedPostgresQueryResponse{DatabaseID: db, Truncated: true,
			Columns: []api.ManagedPostgresQueryColumn{{Name: "customer"}, {Name: "note"}}}
		for range 15 {
			q.Rows = append(q.Rows, []*string{&name, nil})
		}
		q.RowCount = len(q.Rows)
		return q, nil
	}
	for field, value := range map[string]any{"max_rows": 1001, "database_id": "missing-db", "filename": "/workspace/leak.csv"} {
		bad := maps.Clone(args)
		bad[field] = value
		expectUnavailable(bad)
	}
	if queries != 0 {
		t.Fatal("an invalid or unbound request reached the provider")
	}
	rotate = true
	expectUnavailable(args)
	rotate = false
	if code := invoke("export", args); code != 200 {
		t.Fatal(code)
	}
	body := resultText(t, f.inbox.messages[len(f.inbox.messages)-1])
	var receipt agentstore.PostgresExport
	if err := json.Unmarshal([]byte(body), &receipt); err != nil || receipt.ID == "" || receipt.RowCount != 15 ||
		!receipt.Truncated || receipt.Bytes == 0 || strings.Contains(body, "private") || strings.Contains(body, "SELECT") {
		t.Fatal(body, err)
	}
	n := len(f.inbox.messages)
	if code := invoke("export", args); code != 200 || len(f.inbox.messages) != n || queries != 2 {
		t.Fatalf("replay returned HTTP %d and ran %d queries", code, queries)
	}
	change := maps.Clone(args)
	change["sql"] = "SELECT 1"
	if code := invoke("export", change); code != 409 || queries != 2 {
		t.Fatalf("changed replay returned HTTP %d and ran %d queries", code, queries)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.SetPathValue("id", receipt.ID)
	acct := state.Account{ID: callbackAccount}
	key := state.APIKey{Scopes: []string{api.ScopeDeployWrite}}
	r = r.WithContext(middleware.WithPrincipal(r.Context(), acct, &key, nil))
	f.h.DownloadAgentArtifact(w, r, callbackAccount, eventApp)
	if w.Code != http.StatusNotFound {
		t.Fatalf("export download without data:read returned HTTP %d", w.Code)
	}
	w = httptest.NewRecorder()
	key.Scopes = append(key.Scopes, api.ScopeDataRead)
	f.h.DownloadAgentArtifact(w, r, callbackAccount, eventApp)
	if w.Code != 200 || int64(w.Body.Len()) != receipt.Bytes {
		t.Fatalf("artifact download HTTP %d", w.Code)
	}
	rows, err := csv.NewReader(bytes.NewReader(w.Body.Bytes())).ReadAll()
	if err != nil || len(rows) != receipt.RowCount+1 || rows[0][0] != "customer" || rows[1][0] != note || rows[1][1] != "" {
		t.Fatalf("CSV: %v %v", rows, err)
	}
	ref := map[string]string{"artifact_id": receipt.ID}
	if text := f.call(t, "sibling", "get_artifact", "foreign", ref); !strings.Contains(text, "No available") {
		t.Fatal(text)
	}
	files := map[string]string{"artifact_id": receipt.ID, "session_id": sb.ID, "path": "report.csv"}
	queueFileCall(t, f, "worker", "get_artifact", "import", files)
	action := nextExec(t, f, sb, api.SandboxExecActionArtifactImport)
	if ok, err := f.store.CanTransferAgentArtifact(t.Context(), action.ID); !ok || err != nil ||
		action.Args.Key != receipt.ID || action.Args.Text != receipt.SHA256 {
		t.Fatal(ok, err, action.Args)
	}
	finishExec(t, f, sb, action, receipt.AgentArtifactReceipt)
	if text := f.call(t, "worker", "delete_artifact", "delete", ref); !strings.Contains(text, `"deleted":true`) {
		t.Fatal(text)
	}
	if err := f.h.SweepAgentArtifacts(t.Context()); err != nil {
		t.Fatal(err)
	}
	if code := invoke("export", args); code != 410 || queries != 2 {
		t.Fatalf("deleted export replay returned HTTP %d and ran %d queries", code, queries)
	}
}
