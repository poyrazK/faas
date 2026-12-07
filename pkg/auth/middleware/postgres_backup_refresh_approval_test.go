package middleware_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresBackupRefreshRequiresExactAgentApproval(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "backup-approval@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, account.ID, hash, "backup-agent", []string{api.ScopeAgent, api.ScopeManagedPostgresManage})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAPIKeyApprovalCategories(ctx, key.ID, []string{}); err != nil {
		t.Fatal(err)
	}
	mw := &authmw.Middleware{Authn: store}
	gate := func(path, digest string) *api.AgentApprovalPendingInfo {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"plan_digest":"`+digest+`"}`))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if !mw.RequireAgentApprovalForPostgresBackupRefresh(w, r, account, &key) {
			return nil
		}
		var p api.Problem
		if w.Code != http.StatusPreconditionRequired || json.Unmarshal(w.Body.Bytes(), &p) != nil || p.AgentApproval == nil {
			t.Fatalf("approval response = %d %s", w.Code, w.Body.String())
		}
		return p.AgentApproval
	}
	const root = "/v1/postgres/databases/51942b2f-7d08-4d07-ac6e-b973fe20dfae/backup-refreshes/"
	const operation = root + "110d6f54-ef70-4d77-b7de-28c084ab46ce"
	digest := strings.Repeat("a", 64)
	approval := gate(operation, digest)
	if approval == nil {
		t.Fatal("agent opted out of mandatory backup approval")
	}
	if err := store.DecideAgentApproval(ctx, approval.ID, true, account.ID, ""); err != nil {
		t.Fatal(err)
	}
	if changed := gate(operation, strings.Repeat("b", 64)); changed == nil || changed.ID == approval.ID {
		t.Fatal("original approval authorized a changed plan")
	}
	if changed := gate(root+"d38e23e3-63d7-4827-9f8d-58db07b794e2", digest); changed == nil || changed.ID == approval.ID {
		t.Fatal("original approval authorized another operation")
	}
	for range 2 {
		if gate(operation, digest) != nil {
			t.Fatal("approved request could not resume with the same operation")
		}
	}
	linked := "/v1/projects/shop/backup-schedule-changes/51942b2f-7d08-4d07-ac6e-b973fe20dfae/recovery/110d6f54-ef70-4d77-b7de-28c084ab46ce?database=orders"
	linkedApproval := gate(linked, digest)
	if linkedApproval == nil || linkedApproval.ID == approval.ID {
		t.Fatal("database refresh approval was reused for a project recovery")
	}
	if err := store.DecideAgentApproval(ctx, linkedApproval.ID, true, account.ID, ""); err != nil {
		t.Fatal(err)
	}
	if changed := gate(strings.Replace(linked, "/shop/", "/other/", 1), digest); changed == nil || changed.ID == linkedApproval.ID {
		t.Fatal("linked approval authorized another project")
	}
	if gate(linked, digest) != nil {
		t.Fatal("approved project recovery could not resume")
	}
}
