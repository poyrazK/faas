package apidserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Prod hunt r90: an apps:read key cannot export the account and reads only
// app-scoped audit events, never sign-ins.
func TestAppsReadKeyCannotExportOrReadAccountAudit(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "r90@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	pt, hash, _ := api.GenerateAPIKey()
	if _, err := store.CreateAPIKey(ctx, acct.ID, hash, "read-only", []string{api.ScopeAppsRead}); err != nil {
		t.Fatal(err)
	}
	subject := acct.ID
	if err := store.AppendEvent(ctx, "user", "auth.login", &subject, []byte(`{"ip":"203.0.113.9","user_agent":"x"}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEvent(ctx, "user", "app.renamed", &subject, []byte(`{"app_id":"a1"}`)); err != nil {
		t.Fatal(err)
	}
	h := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", noopNotifier{}).handler()
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+pt)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := get("/v1/account/export"); rec.Code != http.StatusForbidden {
		t.Fatalf("apps:read export = %d %s; want 403", rec.Code, rec.Body)
	}
	rec := get("/v1/audit-events")
	if rec.Code != http.StatusOK {
		t.Fatalf("audit events = %d %s", rec.Code, rec.Body)
	}
	var list api.ListAuditEventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Events) != 1 || list.Events[0].Kind != "app.renamed" {
		t.Fatalf("apps:read audit events = %+v; want only the app event", list.Events)
	}
}

func TestAppScopedAuditEvent(t *testing.T) {
	for _, c := range []struct {
		kind string
		data string
		want bool
	}{
		{"app.renamed", `{"app_id":"a"}`, true},
		{"auth.login", `{"app_id":"a"}`, false},
		{"key.created", `{"key_id":"k"}`, false},
		{"account.exported", ``, false},
	} {
		if got := appScopedAuditEvent(c.kind, json.RawMessage(c.data)); got != c.want {
			t.Errorf("appScopedAuditEvent(%q, %s) = %v; want %v", c.kind, c.data, got, c.want)
		}
	}
}
