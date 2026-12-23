// adr: 20261217133700
package apidserver

import (
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHostedApprovalActiveWithAccountScopedKey(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "approval-owner@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{
		Slug: state.PersonalOrgSlug(account.ID), Personal: true, PersonalOwnerAccountID: &account.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{
		AccountID: account.ID, OrgID: org.ID, Slug: "approvals", Type: state.AppTypeApp, Status: state.AppActive,
	})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{
		ID: uuid.NewString(), AppID: app.ID, AccountID: account.ID, Enabled: true,
	}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, account.ID, hash, "approval-agent", []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite})
	if err != nil {
		t.Fatal(err)
	}
	if key.OrgID != "" {
		t.Fatalf("expected an account-scoped key, got org %q", key.OrgID)
	}

	s := server{store: store}
	scope := state.HostedApprovalScope{
		AccountID: account.ID, OrgID: org.ID, KeyID: key.ID, AppID: app.ID, EndpointID: endpoint.ID,
	}
	if active, err := s.hostedApprovalActive(ctx, scope, store); err != nil || !active {
		t.Fatalf("active approval watch = %t, err = %v", active, err)
	}
}
