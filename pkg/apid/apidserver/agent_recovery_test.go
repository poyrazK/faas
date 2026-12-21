// adr: 20261216063414
package apidserver_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func seedAgentRollbackPair(t *testing.T, store *state.MemStore, app state.App) (state.Deployment, state.Deployment) {
	t.Helper()
	ctx := t.Context()
	seed := func(at time.Time, traffic int) state.Deployment {
		t.Helper()
		// The in-memory store defaults to compact IDs. Use production UUIDs.
		d, err := store.CreateDeployment(ctx, state.Deployment{
			ID: uuid.NewString(), AppID: app.ID, Scope: api.DefaultEnvScope,
			ImageDigest: apidserver.AppTaskTestDigest, Kind: state.DeploymentKindImage, Status: state.DeployLive,
			TrafficPercent: traffic, TrafficPercentExplicit: true, CreatedAt: at,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/candidate/"+d.ID, "candidate/"+d.ID, 4096); err != nil {
			t.Fatal(err)
		}
		return d
	}
	now := time.Now().UTC()
	target, current := seed(now.Add(-time.Minute), 100), seed(now, 0)
	if _, err := store.UpdateDeploymentTraffic(ctx, current.ID, 100); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, current.ID); err != nil {
		t.Fatal(err)
	}
	return target, current
}

func TestAgentRollbackRequiresExactHumanDecision(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_CHECKED_ROLLBACK", "1")
	e := apidserver.Setup(t, api.PlanPro)
	s, store, acct, ctx := *e.S(), *e.Store(), *e.Acct(), t.Context()
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(&memCallbackRevocations{at: make(map[string]time.Time)})
	org, err := store.CreateOrg(ctx, state.Org{
		Slug: state.PersonalOrgSlug(acct.ID), Name: "Personal", Personal: true,
		PersonalOwnerAccountID: &acct.ID, Plan: acct.Plan, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, acct.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: "checkout", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	target, current := seedAgentRollbackPair(t, store, app)
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, acct.ID, hash, "recovery-agent", []string{api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeAgent})
	if err != nil {
		t.Fatal(err)
	}
	ep, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{ID: uuid.NewString(), AccountID: acct.ID, AppID: app.ID, Enabled: true}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	callback := e.Do(t, "POST", "/v1/agent-callbacks", api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "incident", Kinds: []string{api.AgentCallbackKindToolResult}}, nil)
	var cb api.AgentCallbackResponse
	if callback.Code != 201 || json.Unmarshal(callback.Body.Bytes(), &cb) != nil {
		t.Fatal(callback.Code, callback.Body.String())
	}
	headers := map[string]string{"Authorization": "Bearer " + plaintext}
	invoke := func(id, tool, from, to, approval string) string {
		t.Helper()
		args := map[string]string{"expected_current_deployment_id": from, "target_deployment_id": to}
		if approval != "" {
			args["approval_id"] = approval
		}
		resp := e.Do(t, "POST", "/v1/agent-tools/invoke", map[string]any{"operation": "gregale_" + tool, "id": id, "group_id": "incident", "callback_url": cb.URL, "arguments": args}, headers)
		if resp.Code != 200 {
			t.Fatal(id, resp.Code, resp.Body.String())
		}
		hist, err := store.ReadManagedRealtimeChannelHistory(ctx, ep.ID, api.AgentInboxChannel, 0, 25)
		var msg struct{ Text string }
		n := len(hist.Messages)
		if err != nil || n == 0 || json.Unmarshal(hist.Messages[n-1].Data, &msg) != nil {
			t.Fatal(id, err)
		}
		return msg.Text
	}
	const request = "request_rollback"
	if plan := invoke("plan", "plan_rollback", current.ID, target.ID, ""); !strings.Contains(plan, `"status":"eligible"`) {
		t.Fatal("plan", plan)
	}
	if rows, err := store.ListAgentApprovalsForKey(ctx, key.ID, 10); err != nil || len(rows) != 0 {
		t.Fatal("planning created approval", err)
	}
	propose := func(id string) string {
		t.Helper()
		body := invoke(id, request, current.ID, target.ID, "")
		var receipt struct {
			ID string `json:"approval_id"`
		}
		if json.Unmarshal([]byte(body), &receipt) != nil || receipt.ID == "" || !strings.Contains(body, "agent_approval=") {
			t.Fatal("review receipt", body)
		}
		row, err := store.AgentApproval(ctx, receipt.ID)
		if err != nil || row.KeyID != key.ID || row.Status != api.AgentApprovalPending || !strings.Contains(row.Reason, current.ID) || !strings.Contains(row.Reason, target.ID) {
			t.Fatal("unbound proposal", row, err)
		}
		return receipt.ID
	}
	denied := propose("deny")
	if err := store.DecideAgentApproval(ctx, denied, false, acct.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := invoke("denied", request, current.ID, target.ID, denied); !strings.Contains(got, "denied") {
		t.Fatal(got)
	}
	id := propose("propose")
	if got := invoke("pending", request, current.ID, target.ID, id); !strings.Contains(got, "pending") {
		t.Fatal(got)
	}
	if err := store.DecideAgentApproval(ctx, id, true, acct.ID, ""); err != nil {
		t.Fatal(err)
	}
	invoke("propose", request, current.ID, target.ID, "")
	if got := invoke("changed", request, current.ID, uuid.NewString(), id); !strings.Contains(got, "unavailable") {
		t.Fatal("swapped release accepted", got)
	}
	if _, err := store.GetCheckedRollback(ctx, acct.ID, app.ID, id); !errors.Is(err, state.ErrNotFound) {
		t.Fatal("premature operation", err)
	}
	for _, call := range []string{"approved", "repeat"} {
		body := invoke(call, request, current.ID, target.ID, id)
		if !strings.Contains(body, `"operation_id":"`+id+`"`) || !strings.Contains(body, "preparing") {
			t.Fatal(call, body)
		}
	}
	a, err := store.AgentApproval(ctx, id)
	if err != nil || a.Status != api.AgentApprovalConsumed {
		t.Fatal(a.Status, err)
	}
	op, err := store.GetCheckedRollback(ctx, acct.ID, app.ID, id)
	if err != nil || op.TargetDeploymentID != target.ID || op.CurrentDeploymentID != current.ID {
		t.Fatal(op, err)
	}
}
