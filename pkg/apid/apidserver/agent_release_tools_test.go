// adr: 20261216153300
package apidserver_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestHostedAgentReleaseTools(t *testing.T) {
	t.Setenv("FAAS_AGENT_OBSERVABILITY", "1")
	t.Setenv("FAAS_AGENT_APP_CHANGES", "1")
	t.Setenv("FAAS_AGENT_RELEASES", "1")
	t.Setenv("FAAS_AGENT_CHECKED_ROLLBACK", "0")
	t.Setenv("FAAS_AGENT_PUBLIC_ENV_KEYS", "")
	t.Run("first release", func(t *testing.T) {
		e := apidserver.Setup(t, api.PlanPro)
		ctx, store := t.Context(), *e.Store()
		app, _, call := agentChangeFixture(t, &e)
		d, err := store.CreateDeployment(ctx, state.Deployment{ID: uuid.NewString(), AppID: app.ID, Scope: api.DefaultEnvScope,
			Status: state.DeployLive, ImageDigest: apidserver.AppTaskTestDigest, Kind: state.DeploymentKindImage, TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/staged", "staged", 1024); err != nil {
			t.Fatal(err)
		}
		args := map[string]any{"deployment_id": d.ID}
		plan := call("plan", "plan_promotion", args)
		if plan["previous_deployment_id"] != "" || plan["traffic_percent"] != float64(100) {
			t.Fatal(plan)
		}
		args["review_id"] = plan["review_id"]
		ask := call("ask", "request_promotion", args)
		id, _ := ask["approval_id"].(string)
		if err := store.DecideAgentApproval(ctx, id, true, app.AccountID, ""); err != nil {
			t.Fatal(err, ask)
		}
		args["approval_id"] = id
		if got := call("apply", "request_promotion", args); got["status"] != "accepted" || got["previous_deployment_id"] != "" {
			t.Fatal(got)
		}
		if current, err := store.DeploymentByID(ctx, d.ID); err != nil || current.TrafficPercent != 100 {
			t.Fatal("first promotion", err)
		}
	})
	e := apidserver.Setup(t, api.PlanPro)
	ctx, store := t.Context(), *e.Store()
	app, _, call := agentChangeFixture(t, &e)
	_, current := seedAgentRollbackPair(t, store, app)
	candidate, err := store.CreateDeployment(ctx, state.Deployment{
		ID: uuid.NewString(), AppID: app.ID, Scope: api.DefaultEnvScope, Status: state.DeployLive,
		ImageDigest: apidserver.AppTaskTestDigest, Kind: state.DeploymentKindImage,
		TrafficPercentExplicit: true, CreatedAt: time.Now().UTC().Add(time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, candidate.ID, "/private/path", "private-object", 1024); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"deployment_id": candidate.ID}
	list := call("list", "list_deployments", map[string]any{})
	rows, ok := list["deployments"].([]any)
	if !ok || len(rows) != 3 || rows[0].(map[string]any)["deployment_id"] != candidate.ID {
		t.Fatal(list)
	}
	got := call("read", "get_deployment", args)
	if got["live"] != true || got["materialized"] != true || got["traffic_percent"] != float64(0) {
		t.Fatal(got)
	}
	approve := func(receipt map[string]any, method, path, want string) string {
		t.Helper()
		id, _ := receipt["approval_id"].(string)
		a, err := store.AgentApproval(ctx, id)
		if receipt["status"] != "requested" || err != nil || a.Method != method || a.Path != path ||
			!strings.Contains(a.Reason, candidate.ID) || !strings.Contains(a.Reason, want) {
			t.Fatal(receipt, a, err)
		}
		if err := store.DecideAgentApproval(ctx, id, true, app.AccountID, ""); err != nil {
			t.Fatal(err)
		}
		return id
	}
	var probes atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probes.Add(1)
		var req api.DeploymentResponseCheckRequest
		if r.URL.Query().Get("deployment_id") != candidate.ID || r.Header.Get("Authorization") != "" ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/ready" || req.AppID != app.ID || req.Scope != api.DefaultEnvScope || req.Trace {
			t.Error("incorrect gateway request")
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: app.ID, DeploymentID: candidate.ID, Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), HTTPStatus: 503, Body: "private-result"})
	}))
	defer gateway.Close()
	(*e.S()).WithGatewaydControlURL(gateway.URL)
	probe := maps.Clone(args)
	probe["path"] = "/ready"
	ask := call("ask-probe", "request_response_check", probe)
	probe["approval_id"] = ask["approval_id"]
	if pending := call("wait-probe", "request_response_check", probe); pending["status"] != "pending" || probes.Load() != 0 {
		t.Fatal(pending)
	}
	approve(ask, "POST", "/v1/apps/changes/deployments/"+candidate.ID+"/response-check", "/ready")
	checked := call("probe", "request_response_check", probe)
	raw, _ := json.Marshal([]any{list, got, checked})
	if checked["status"] != "checked" || checked["http_status"] != float64(503) || checked["http_2xx"] != false ||
		checked["public_access_verified"] != false || strings.Contains(string(raw), "private") {
		t.Fatal(checked)
	}
	if replay := call("probe-again", "request_response_check", probe); replay["status"] != "unknown" || probes.Load() != 1 {
		t.Fatal(replay, probes.Load())
	}
	// A response check never changes traffic or authorizes a promotion.
	if old := call("old", "plan_promotion", map[string]any{"deployment_id": current.ID}); old["status"] != "blocked" {
		t.Fatal(old)
	}
	propose := func(label string) map[string]any {
		t.Helper()
		plan := call(label+"-plan", "plan_promotion", args)
		if plan["status"] != "planned" || plan["requires_approval"] != true {
			t.Fatal(plan)
		}
		change := maps.Clone(args)
		change["review_id"] = plan["review_id"]
		ask := call(label+"-ask", "request_promotion", change)
		change["approval_id"] = approve(ask, "PATCH", "/v1/deployments/"+candidate.ID+"/traffic", current.ID)
		return change
	}
	stale := propose("first")
	ram := 512
	if _, err := store.UpdateApp(ctx, app.ID, state.UpdateAppParams{RAMMB: &ram}); err != nil {
		t.Fatal(err)
	}
	if blocked := call("stale", "request_promotion", stale); blocked["code"] != "review_changed" {
		t.Fatal(blocked)
	}
	if d, err := store.DeploymentByID(ctx, candidate.ID); err != nil || d.TrafficPercent != 0 {
		t.Fatal("premature traffic", err)
	}
	change := propose("fresh")
	accepted := call("apply", "request_promotion", change)
	if accepted["status"] != "accepted" || accepted["deployment_id"] != candidate.ID || accepted["previous_deployment_id"] != current.ID {
		t.Fatal(accepted)
	}
	if d, err := store.DeploymentByID(ctx, candidate.ID); err != nil || d.TrafficPercent != 100 {
		t.Fatal("not promoted", err)
	}
	if _, err := store.UpdateDeploymentTraffic(ctx, current.ID, 100); err != nil {
		t.Fatal(err)
	}
	if again := call("replay", "request_promotion", change); !maps.Equal(again, accepted) {
		t.Fatal(again)
	}
	receipt := call("receipt", "get_promotion", map[string]any{"attempt_id": accepted["attempt_id"]})
	if receipt["status"] != "accepted" || receipt["deployment_id"] != candidate.ID {
		t.Fatal(receipt)
	}
	if d, err := store.DeploymentByID(ctx, candidate.ID); err != nil || d.TrafficPercent != 0 {
		t.Fatal("receipt recovery changed traffic", err)
	}
}
