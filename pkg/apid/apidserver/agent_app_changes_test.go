// adr: 20261216093500
package apidserver_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func agentChangeFixture(t *testing.T, e *apidserver.TestEnv, extraScopes ...string) (state.App, state.APIKey, func(string, string, map[string]any) map[string]any) {
	t.Helper()
	app, key, invoke := agentToolTextFixture(t, e, extraScopes...)
	return app, key, func(id, op string, args map[string]any) map[string]any {
		t.Helper()
		body := invoke(id, op, args)
		var reply map[string]any
		if json.Unmarshal([]byte(body), &reply) != nil {
			t.Fatal(id, body)
		}
		return reply
	}
}

func agentToolTextFixture(t *testing.T, e *apidserver.TestEnv, extraScopes ...string) (state.App, state.APIKey, func(string, string, map[string]any) string) {
	t.Helper()
	s, store, acct, ctx := *e.S(), *e.Store(), *e.Acct(), t.Context()
	s.ConfigureAgentsForTest()
	s.SetAgentCallbackRevocationsForTest(&memCallbackRevocations{at: make(map[string]time.Time)})
	if err := store.MarkAccountEmailVerified(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	org, err := store.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(acct.ID), Name: "Personal", Personal: true, PersonalOwnerAccountID: &acct.ID, Plan: acct.Plan, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddOrgMember(ctx, org.ID, acct.ID, state.OrgRoleOwner, nil); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: org.ID, Slug: "changes", RAMMB: 256, MaxConcurrency: 3, Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	token, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	scopes := []string{api.ScopeAgent, api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeEnvWrite}
	key, err := store.CreateAPIKey(ctx, acct.ID, hash, "release-agent", append(scopes, extraScopes...))
	if err != nil {
		t.Fatal(err)
	}
	ep, err := store.CreateManagedRealtimeEndpointIfUnderQuota(ctx, state.ManagedRealtimeEndpoint{ID: uuid.NewString(), AccountID: acct.ID, AppID: app.ID, Enabled: true}, 10, 10)
	if err != nil {
		t.Fatal(err)
	}
	callback := e.Do(t, "POST", "/v1/agent-callbacks", api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "release", Kinds: []string{api.AgentCallbackKindToolResult}}, nil)
	var cb api.AgentCallbackResponse
	if callback.Code != 201 || json.Unmarshal(callback.Body.Bytes(), &cb) != nil {
		t.Fatal("callback", callback.Code)
	}
	headers := map[string]string{"Authorization": "Bearer " + token}
	invoke := func(id, op string, args map[string]any) string {
		t.Helper()
		r := e.Do(t, "POST", "/v1/agent-tools/invoke", map[string]any{"operation": "gregale_" + op, "id": id, "group_id": "release", "callback_url": cb.URL, "arguments": args}, headers)
		if r.Code != 200 {
			t.Fatal(id, r.Code, r.Body.String())
		}
		hist, err := store.ReadManagedRealtimeChannelHistory(ctx, ep.ID, api.AgentInboxChannel, 0, 20)
		var msg struct{ Text string }
		n := len(hist.Messages)
		if err != nil || n == 0 || json.Unmarshal(hist.Messages[n-1].Data, &msg) != nil {
			t.Fatal(id, err)
		}
		return msg.Text
	}
	return app, key, invoke
}

func TestAgentAppChanges(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_CHECKED_ROLLBACK", "0")
	t.Setenv("FAAS_AGENT_APP_CHANGES", "1")
	t.Setenv("FAAS_AGENT_PUBLIC_ENV_KEYS", "LOG_LEVEL")
	for _, tc := range []struct {
		tool           string
		args           map[string]any
		status, reason string
	}{
		{"deployment", map[string]any{"image": "registry.example/app@sha256:" + strings.Repeat("b", 64)}, "accepted", "zero traffic"},
		{"scaling", map[string]any{"min_instances": 1, "max_instances": 3}, "bounds_match", "min 1, max 3"},
		{"env_change", map[string]any{"key": "LOG_LEVEL", "action": "set", "value": "info"}, "applied", `LOG_LEVEL="info"`},
		{"env_change", map[string]any{"key": "LOG_LEVEL", "action": "delete"}, "applied", "Delete public variable LOG_LEVEL"},
	} {
		name := tc.tool
		if action, ok := tc.args["action"].(string); ok {
			name += "/" + action
		}
		t.Run(name, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanPro)
			store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
			app, key, call := agentChangeFixture(t, &e)
			if tc.tool == "scaling" {
				seedAgentRollbackPair(t, store, app)
			}
			if tc.args["action"] == "delete" {
				zero := int64(0)
				seed := api.EnvBatchRequest{RequestID: uuid.NewString(), ExpectedRevision: &zero,
					Values: map[string]string{"LOG_LEVEL": "debug", "PRESERVED": "yes"}}
				if r := e.Do(t, "POST", "/v1/apps/changes/env/batch", seed, nil); r.Code != 200 {
					t.Fatal("seed env", r.Code)
				}
			}
			invoke := func(id, verb string, args map[string]any) map[string]any { return call(id, verb+"_"+tc.tool, args) }
			args := maps.Clone(tc.args)
			plan := invoke("plan", "plan", args)
			if plan["status"] != "planned" || plan["review_id"] == nil {
				t.Fatal(plan)
			}
			if rows, err := store.ListAgentApprovalsForKey(ctx, key.ID, 10); err != nil || len(rows) != 0 {
				t.Fatal("plan created a request", err)
			}
			args["review_id"] = plan["review_id"]
			proposal := invoke("ask", "request", args)
			id, _ := proposal["approval_id"].(string)
			if id == "" || proposal["status"] != "requested" {
				t.Fatal(proposal)
			}
			a, err := store.AgentApproval(ctx, id)
			if err != nil || a.KeyID != key.ID || !strings.Contains(a.Reason, tc.reason) || a.Status != api.AgentApprovalPending {
				t.Fatal(a, err)
			}
			args["approval_id"] = id
			if got := invoke("pending", "request", args); got["status"] != "pending" {
				t.Fatal(got)
			}
			if err := store.DecideAgentApproval(ctx, id, true, acct.ID, ""); err != nil {
				t.Fatal(err)
			}
			got := invoke("apply", "request", args)
			if got["status"] != tc.status {
				t.Fatal("apply", got)
			}
			// The first native batch records a baseline before the applied
			// revision. Capture both so replay cannot add another revision.
			var applied []state.ConfigRevision
			if tc.tool == "env_change" {
				count, values := 2, map[string]string{"LOG_LEVEL": "info"}
				if tc.args["action"] == "delete" {
					count, values = 3, map[string]string{"PRESERVED": "yes"}
				}
				applied, err = store.ListConfigRevisions(ctx, app.ID, api.DefaultEnvScope, 5)
				if err != nil || len(applied) != count || applied[count-1].Source != state.ConfigSourceBaseline ||
					applied[0].Source != state.ConfigSourceEnvBatch || !maps.Equal(applied[0].Variables, values) ||
					got["revision"] != float64(applied[0].Revision) {
					t.Fatal("env change", len(applied), got, err)
				}
			}
			if replay := invoke("repeat", "request", args); !maps.Equal(replay, got) {
				t.Fatal("repeat", replay)
			}
			a, err = store.AgentApproval(ctx, id)
			if err != nil || a.Status != api.AgentApprovalConsumed {
				t.Fatal(a.Status, err)
			}
			switch tc.tool {
			case "deployment":
				rows, err := store.ListDeploymentsForApp(ctx, app.ID, 100, 0)
				if err != nil || len(rows) != 1 || rows[0].TrafficPercent != 0 || rows[0].ID != got["deployment_id"] {
					t.Fatal("deployment", len(rows), err)
				}
			case "scaling":
				modified, err := store.AppByID(ctx, app.ID)
				if err != nil || modified.ScalingPolicy == nil || modified.ScalingPolicy.MinInstances != 1 || modified.ScalingPolicy.MaxInstances != 3 ||
					modified.ScalingPolicy.ScaleOutCooldownS != 5 || modified.ScalingPolicy.ScaleInCooldownS != 60 {
					t.Fatal("scaling", modified.ScalingPolicy, err)
				}
			case "env_change":
				rows, err := store.ListConfigRevisions(ctx, app.ID, api.DefaultEnvScope, 5)
				if err != nil || len(rows) != len(applied) || rows[0].Revision != applied[0].Revision {
					t.Fatal("env revision", len(rows), err)
				}
			}
		})
	}
}
