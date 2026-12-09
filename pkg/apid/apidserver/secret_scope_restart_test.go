// adr: 20261128195037
package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// scopedRestartApp seeds a project app whose production environment is
// served from productionScope, with a live staging deployment beside it.
func scopedRestartApp(t *testing.T, e *apidserver.TestEnv, productionScope string) (state.App, map[string]state.Deployment) {
	t.Helper()
	ctx, store, acct := context.Background(), *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-api", WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	deployments := make(map[string]state.Deployment)
	for _, scope := range []string{productionScope, "staging"} {
		deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage,
			ImageDigest: "sha256:abc", Status: state.DeployLive, TrafficPercent: 100})
		if err != nil {
			t.Fatal(err)
		}
		deployments[scope] = deployment
	}
	return app, deployments
}

// A fresh restart named for one environment refreshes only that
// environment's deployment: `env set --env staging --restart` used to
// restart production too.
func TestFreshRestartScopedToOneEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, productionScope, query, wantScope string
	}{
		{name: "staging", productionScope: "production", query: "staging", wantScope: "staging"},
		{name: "production lane", productionScope: "production", query: "production", wantScope: "production"},
		// The legacy default lane is not a project environment schedd can
		// select, so production on it refreshes the whole app as before.
		{name: "production on the default lane", productionScope: api.DefaultEnvScope, query: "production", wantScope: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := apidserver.Setup(t, api.PlanPro)
			app, deployments := scopedRestartApp(t, &e, tc.productionScope)
			running := tc.wantScope
			if running == "" {
				running = tc.productionScope
			}
			if _, err := (*e.Store()).CreateInstance(context.Background(), app.ID, deployments[running].ID, "running", 512, state.DefaultLocalNodeName, uuid.NewString()); err != nil {
				t.Fatal(err)
			}
			notifier := &apidserver.RuntimeConfigRestartNotifier{}
			*(*e.S()).Notif() = notifier
			rec := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/restart?fresh=true&scope="+tc.query, nil, nil)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("restart = %d %s", rec.Code, rec.Body.String())
			}
			var payload struct {
				AppID  string  `json:"app_id"`
				WakeID string  `json:"wake_id"`
				Scope  *string `json:"scope"`
			}
			if *notifier.Channel() != db.NotifyRuntimeConfigRestart || json.Unmarshal([]byte(*notifier.Payload()), &payload) != nil {
				t.Fatalf("notification %q %q", *notifier.Channel(), *notifier.Payload())
			}
			if payload.AppID != app.ID || payload.WakeID == "" {
				t.Fatalf("payload = %s", *notifier.Payload())
			}
			// An unscoped refresh omits the key: schedd rejects an empty scope.
			got := "<absent>"
			if payload.Scope != nil {
				got = *payload.Scope
			}
			if want := map[bool]string{true: "<absent>", false: tc.wantScope}[tc.wantScope == ""]; got != want {
				t.Fatalf("payload scope = %s, want %s", got, want)
			}
			// A scoped restart stamps only its scope: the app-wide stamp
			// would invalidate every environment's snapshots.
			_, stamped, err := (*e.Store()).AppRuntimeConfigChangedAt(context.Background(), app.ID)
			if err != nil || stamped != (tc.wantScope == "") {
				t.Fatalf("app-wide runtime config stamp set = %v (%v), want %v", stamped, err, tc.wantScope == "")
			}
		})
	}
}

// A scoped restart of an environment with nothing running queues nothing
// and says so: schedd's scoped refresh would do no work, and a caller
// waiting for the wake id would wait until its timeout.
func TestFreshRestartOfAnIdleEnvironmentReportsNotRunning(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, deployments := scopedRestartApp(t, &e, "production")
	if _, err := (*e.Store()).CreateInstance(context.Background(), app.ID, deployments["production"].ID, "running", 512, state.DefaultLocalNodeName, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	notifier := &apidserver.RuntimeConfigRestartNotifier{}
	*(*e.S()).Notif() = notifier
	rec := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/restart?fresh=true&scope=staging", nil, nil)
	var out map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || out["not_running"] != true || out["wake_id"] != nil {
		t.Fatalf("restart = %d %s, want not_running", rec.Code, rec.Body.String())
	}
	if *notifier.Channel() != "" {
		t.Fatalf("queued %q for an idle environment", *notifier.Payload())
	}
	// The restart claim was not taken: a production restart still runs.
	if rec := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/restart?fresh=true&scope=production", nil, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("production restart after the idle one = %d %s", rec.Code, rec.Body.String())
	}
}

func TestRestartScopeRequiresFresh(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app, _ := scopedRestartApp(t, &e, "production")
	if rec := e.Do(t, http.MethodPost, "/v1/apps/"+app.Slug+"/restart?scope=staging", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("restart without fresh = %d %s, want 400", rec.Code, rec.Body.String())
	}
}

// Undo and revision history named "production" read the scope production is
// served from, where its writes recorded their revisions. On the legacy
// default lane `env rotate --undo KEY --env production` found nothing.
func TestSecretUndoFollowsTheServingLane(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	t.Cleanup(apidserver.WithTestRecipient(t))
	app, _ := scopedRestartApp(t, &e, api.DefaultEnvScope)
	base := "/v1/apps/" + app.Slug + "/secrets/TOKEN"
	for _, value := range []string{"first_value", "second_value"} {
		if rec := e.Do(t, http.MethodPut, base+"?scope=production&guard=false", api.PutAppSecretRequest{Value: value}, nil); rec.Code != http.StatusOK {
			t.Fatalf("set %s = %d %s", value, rec.Code, rec.Body.String())
		}
	}
	rec := e.Do(t, http.MethodGet, "/v1/apps/"+app.Slug+"/config/revisions?scope=production", nil, nil)
	var revisions api.ListConfigRevisionsResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &revisions) != nil || len(revisions.Revisions) == 0 {
		t.Fatalf("revisions = %d %s, want the production writes", rec.Code, rec.Body.String())
	}
	rec = e.Do(t, http.MethodPost, base+"/undo?scope=production", nil, nil)
	var undone api.ConfigRollbackResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &undone) != nil || len(undone.SecretsRestored) != 1 || undone.SecretsRestored[0] != "TOKEN" {
		t.Fatalf("undo = %d %s, want TOKEN restored", rec.Code, rec.Body.String())
	}
}
