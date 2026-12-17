// adr: 20261216063414
package agents_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAgentRollbackFencesAndUncertainOutcome(t *testing.T) {
	f, _ := newToolFixture(t)
	f.now = time.Now().UTC()
	ctx, owner := t.Context(), callbackAccount
	ep := f.inbox.endpoints["ep-1"]
	ep.AppID = uuid.NewString()
	store := &evidenceStore{MemStore: state.NewMemStore(), app: state.App{ID: ep.AppID, AccountID: owner, Slug: "service", Status: state.AppActive}}
	org, err := store.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	if err != nil {
		t.Fatal(err)
	}
	store.app.OrgID = org.ID
	ep = registerEvidenceEndpoint(t, f, store, ep)
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, owner, hash, "agent", []string{api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeAgent})
	if err != nil {
		t.Fatal(err)
	}
	f.h.Observations = &agents.Observations{Store: store, RecoveryEnabled: true,
		Health: func(context.Context, state.Account, state.App) api.AppHealthResponse { return api.AppHealthResponse{} }}
	checks, starts := 0, 0
	blocked := false
	caller := keyCaller(owner)
	caller.Observe = func(context.Context, state.App, string) bool { return true }
	caller.Production = &agents.ProductionAccess{KeyID: key.ID, Store: store, ReviewURL: func(id string) string { return "/review/" + id },
		Check: func(context.Context, state.App, api.RollbackRequest) ([]api.BindingCheckFinding, *api.Problem) {
			checks++
			if blocked {
				return nil, api.NewProblem(409, "rollback_deployment_changed", "Deployment changed", "private details")
			}
			return nil, nil
		},
		Start: func(context.Context, state.Account, state.App, api.RollbackRequest) (api.RollbackOperation, *api.Problem) {
			starts++
			return api.RollbackOperation{}, api.ErrCapacity("lost reply")
		}}
	token, _ := f.issue(t, owner, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "one"})
	other, _ := f.issue(t, owner, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "two"})
	args := map[string]string{"expected_current_deployment_id": uuid.NewString(), "target_deployment_id": uuid.NewString()}
	call := func(token, thread string) string {
		t.Helper()
		inv := invocation(token, thread, uuid.NewString(), args)
		inv["operation"] = "gregale_request_rollback"
		n := len(f.inbox.messages)
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != n+1 {
			t.Fatal(code)
		}
		return resultText(t, f.inbox.messages[n])
	}
	caller.AppID = ep.AppID
	call(token, "one")
	caller.AppID = ""
	args["acknowledge_releases"] = "true"
	call(token, "one")
	delete(args, "acknowledge_releases")
	if checks != 0 {
		t.Fatal("workload or release override reached preflight")
	}
	body := call(token, "one")
	var receipt struct {
		ID string `json:"approval_id"`
	}
	if json.Unmarshal([]byte(body), &receipt) != nil || receipt.ID == "" {
		t.Fatal(body)
	}
	if err := store.DecideAgentApproval(ctx, receipt.ID, true, owner, ""); err != nil {
		t.Fatal(err)
	}
	args["approval_id"] = receipt.ID
	call(other, "two")
	caller.Production.KeyID = uuid.NewString()
	call(token, "one")
	caller.Production.KeyID = key.ID
	if checks != 1 || starts != 0 {
		t.Fatal("reused another thread's or key's approval", checks, starts)
	}
	blocked = true
	if got := call(token, "one"); !strings.Contains(got, "rollback_deployment_changed") || strings.Contains(got, "private") || starts != 0 {
		t.Fatal(got)
	}
	blocked = false
	for range 2 {
		if got := call(token, "one"); !strings.Contains(got, `"status":"unknown"`) {
			t.Fatal(got)
		}
	}
	if starts != 1 || checks != 3 {
		t.Fatal("ambiguous outcome retried", starts, checks)
	}
}
