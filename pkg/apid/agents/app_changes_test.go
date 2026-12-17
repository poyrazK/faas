// adr: 20261216093500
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

type changeStore struct {
	*evidenceStore
	review   api.AppReleaseReview
	revision int64
}

func (s *changeStore) ReadReleaseReview(context.Context, string, string) (api.AppReleaseReview, error) {
	return s.review, nil
}
func (s *changeStore) ListConfigRevisions(context.Context, string, string, int) ([]state.ConfigRevision, error) {
	return []state.ConfigRevision{{Revision: s.revision, Variables: map[string]string{"LOG_LEVEL": "private-old-value"}}}, nil
}

func TestAgentAppChangeBoundaries(t *testing.T) {
	f, _ := newToolFixture(t)
	f.now = time.Now().UTC()
	ctx, owner := t.Context(), callbackAccount
	ep := f.inbox.endpoints["ep-1"]
	ep.AppID = uuid.NewString()
	app := state.App{ID: ep.AppID, AccountID: owner, Slug: "web", Status: state.AppActive}
	deployment := uuid.NewString()
	store := &changeStore{evidenceStore: &evidenceStore{MemStore: state.NewMemStore(), app: app}, revision: 7,
		review: api.AppReleaseReview{AppID: ep.AppID, ConfigurationHash: strings.Repeat("a", 64), LatestDeploymentID: deployment, ServingDeploymentIDs: []string{deployment}}}
	org, err := store.CreateOrg(ctx, state.Org{Slug: state.PersonalOrgSlug(owner), Personal: true, PersonalOwnerAccountID: &owner})
	if err != nil {
		t.Fatal(err)
	}
	store.app.OrgID = org.ID
	ep = registerEvidenceEndpoint(t, f, store.evidenceStore, ep)
	_, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	key, err := store.CreateAPIKey(ctx, owner, hash, "agent", []string{api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeEnvWrite, api.ScopeAgent})
	if err != nil {
		t.Fatal(err)
	}
	policy := api.ScalingPolicy{MinInstances: 1, MaxInstances: 4, ScaleInCooldownS: 90}
	changes := &agents.AppChanges{Store: store, PublicKeys: map[string]bool{"LOG_LEVEL": true},
		Policy:     func(*state.ScalingPolicy) *api.ScalingPolicy { return &policy },
		CheckScale: func(state.Account, state.App, *api.UpdateAppRequest) *api.Problem { return nil }}
	f.h.Observations = &agents.Observations{Store: store, Changes: changes}
	caller := keyCaller(owner)
	caller.Account.EmailVerifiedAt = &f.now
	permitted := true
	caller.Observe = func(context.Context, state.App, string) bool { return permitted }
	var writes []any
	caller.Production = &agents.ProductionAccess{Store: store, KeyID: key.ID, EnvWrite: true, ReviewURL: func(id string) string { return "/review/" + id },
		Apply: func(_ context.Context, _ state.Account, _ state.App, _ string, body any) *api.Problem {
			writes = append(writes, body)
			return api.ErrCapacity("private-lost-reply")
		}}
	token, _ := f.issue(t, owner, api.CreateAgentCallbackRequest{EndpointID: ep.ID, ThreadID: "change"})
	invoke := func(op string, args any) string {
		t.Helper()
		inv := invocation(token, "change", uuid.NewString(), args)
		inv["operation"] = "gregale_" + op
		n := len(f.inbox.messages)
		if code := f.invokeAs(t, inv, &caller); code != 200 || len(f.inbox.messages) != n+1 {
			t.Fatal(op, code)
		}
		body := resultText(t, f.inbox.messages[n])
		if strings.Contains(body, "private-") {
			t.Fatal("disclosed stored value or native error", body)
		}
		return body
	}
	reject := func(op string, args any) {
		t.Helper()
		if body := invoke(op, args); !strings.Contains(body, "unavailable") {
			t.Fatal(op, body)
		}
	}
	image := "registry.example/web@sha256:" + strings.Repeat("c", 64)
	env := map[string]any{"key": "LOG_LEVEL", "action": "set", "value": "info"}
	reject("plan_deployment", map[string]any{"image": "registry.example/web:latest"})
	reject("plan_deployment", map[string]any{"image": image, "traffic_percent": 100})
	reject("plan_scaling", map[string]any{"min_instances": 5, "max_instances": 1})
	reject("plan_scaling", map[string]any{"min_instances": 0, "max_instances": nil})
	reject("plan_env_change", map[string]any{"key": "API_SECRET", "value": "secret", "action": "set"})
	reject("plan_env_change", map[string]any{"key": "LOG_LEVEL", "value": "ignored", "action": "delete"})
	caller.Production.EnvWrite = false
	reject("plan_env_change", env)
	caller.Production.EnvWrite = true
	caller.AppID = ep.AppID
	reject("plan_env_change", env)
	caller.AppID = ""
	permitted = false
	reject("plan_env_change", env)
	permitted = true
	approve := func(name string, args map[string]any) string {
		t.Helper()
		var p struct {
			Review string `json:"review_id"`
		}
		if body := invoke("plan_"+name, args); json.Unmarshal([]byte(body), &p) != nil || len(p.Review) != 64 {
			t.Fatal(body)
		}
		args["review_id"] = p.Review
		var a struct {
			ID string `json:"approval_id"`
		}
		if body := invoke("request_"+name, args); json.Unmarshal([]byte(body), &a) != nil || a.ID == "" {
			t.Fatal(body)
		}
		args["approval_id"] = a.ID
		if err := store.DecideAgentApproval(ctx, a.ID, true, owner, ""); err != nil {
			t.Fatal(err)
		}
		return a.ID
	}
	approve("env_change", env)
	env["value"] = "debug"
	reject("request_env_change", env)
	env["value"] = "info"
	store.revision++
	if body := invoke("request_env_change", env); !strings.Contains(body, "review_changed") {
		t.Fatal(body)
	}
	stage := map[string]any{"image": image}
	approve("deployment", stage)
	store.review.ConfigurationHash = strings.Repeat("d", 64)
	if body := invoke("request_deployment", stage); !strings.Contains(body, "review_changed") {
		t.Fatal(body)
	}
	scale := map[string]any{"min_instances": 2, "max_instances": 6}
	id := approve("scaling", scale)
	policy.ScaleInCooldownS++
	if body := invoke("request_scaling", scale); !strings.Contains(body, "review_changed") {
		t.Fatal(body)
	}
	if len(writes) != 0 {
		t.Fatal("stale change dispatched")
	}
	policy.ScaleInCooldownS--
	for range 2 {
		if body := invoke("request_scaling", scale); !strings.Contains(body, "unknown") {
			t.Fatal(body)
		}
	}
	if len(writes) != 1 {
		t.Fatal("retried uncertain change", len(writes))
	}
	req := writes[0].(api.UpdateAppRequest)
	if req.ScalingPolicy.ScaleInCooldownS != 90 || req.ScalingPolicy.ScaleOutCooldownS != 5 ||
		req.ScalingPolicy.MinInstances != 2 || req.ScalingPolicy.MaxInstances != 6 ||
		req.DeploySettingsCondition.ExpectedDeploymentID != deployment || policy.MinInstances != 1 {
		t.Fatal("lost policy fields or native guard")
	}
	if a, err := store.AgentApproval(ctx, id); err != nil || a.Status != api.AgentApprovalConsumed {
		t.Fatal(a, err)
	}
	t.Run("release authorization and replay", func(t *testing.T) {
		reject("list_deployments", map[string]any{})
		changes.Releases = &agents.ReleaseTools{Store: store}
		permitted = false
		reject("get_deployment", map[string]any{"deployment_id": deployment})
		permitted = true
		reject("get_deployment", map[string]any{"deployment_id": "latest"})
		reject("get_promotion", map[string]any{"attempt_id": strings.Repeat("A", 32)})
		reject("list_deployments", map[string]any{"offset": -1})
		reject("request_promotion", map[string]any{"deployment_id": deployment})
		reject("request_promotion", map[string]any{"deployment_id": deployment, "review_id": strings.Repeat("b", 64), "traffic_percent": 10})
		for _, p := range []string{"https://example.org", "//host", "/ready#hash", "/../a", "/%2e%2e/x", "/ready?key=secret", "/x\ny"} {
			reject("request_response_check", map[string]any{"deployment_id": deployment, "path": p})
		}
		store.deployment = state.Deployment{ID: deployment, AppID: uuid.NewString(), Status: state.DeployLive}
		probe := map[string]any{"deployment_id": deployment, "path": "/health"}
		reject("get_deployment", map[string]any{"deployment_id": deployment})
		if body := invoke("request_response_check", probe); !strings.Contains(body, "blocked") {
			t.Fatal(body)
		}
		store.deployment.AppID = ep.AppID
		store.deployment.Scope = "staging"
		reject("get_deployment", map[string]any{"deployment_id": deployment})
		store.deployment.Scope = api.DefaultEnvScope
		calls := 0
		changes.Releases.Probe = func(context.Context, string, string, api.DeploymentResponseCheckRequest) (api.DeploymentResponseCheckResult, *api.Problem) {
			calls++
			return api.DeploymentResponseCheckResult{AppID: ep.AppID, Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), DeploymentID: deployment, HTTPStatus: 204, Body: "private-response"}, nil
		}
		var receipt struct {
			ID string `json:"approval_id"`
		}
		if body := invoke("request_response_check", probe); json.Unmarshal([]byte(body), &receipt) != nil || receipt.ID == "" {
			t.Fatal(body)
		}
		if err := store.DecideAgentApproval(ctx, receipt.ID, true, owner, ""); err != nil {
			t.Fatal(err)
		}
		probe["approval_id"] = receipt.ID
		probe["path"] = "/different"
		reject("request_response_check", probe)
		probe["path"] = "/health"
		store.deployment.Status = state.DeployBuilding
		if body := invoke("request_response_check", probe); !strings.Contains(body, "blocked") || calls != 0 {
			t.Fatal(body, calls)
		}
		store.deployment.Status = state.DeployLive
		if body := invoke("request_response_check", probe); !strings.Contains(body, `"http_2xx":true`) {
			t.Fatal(body)
		}
		if body := invoke("request_response_check", probe); !strings.Contains(body, "unknown") || calls != 1 {
			t.Fatal(body, calls)
		}
	})
}
