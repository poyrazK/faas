package apidserver_test

// adr: 20261219113705

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/projectapps"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestAddAppToProject(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	store, acct := *e.Store(), *e.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "add-app-shop"})
	if err != nil {
		t.Fatal(err)
	}
	app := func(slug string, scopes ...string) {
		t.Helper()
		created, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: project.OrgID, Slug: slug, Type: state.AppTypeApp, RAMMB: 256})
		if err != nil {
			t.Fatal(err)
		}
		for _, scope := range scopes {
			if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: created.ID, Scope: scope, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("b", 64)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	app("add-app-web", "production")
	app("add-app-scoped", "production", "staging")
	post := func(slug string) (int, map[string]any) {
		t.Helper()
		rec := e.Do(t, http.MethodPost, "/v1/projects/"+project.Slug+"/apps", api.AddProjectAppRequest{App: slug}, nil)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, body
	}

	if code, body := post("add-app-web"); code != http.StatusOK || body["project_id"] != project.ID || body["slug"] != "add-app-web" {
		t.Fatalf("move = %d %v, want 200 with project_id %s", code, body, project.ID)
	}
	for _, tc := range []struct {
		slug     string
		wantCode int
		wantType string
	}{
		{slug: "add-app-web", wantCode: http.StatusConflict, wantType: projectapps.CodeAlreadyInProject},
		{slug: "add-app-scoped", wantCode: http.StatusConflict, wantType: projectapps.CodeScoped},
		{slug: "add-app-missing", wantCode: http.StatusNotFound},
	} {
		code, body := post(tc.slug)
		if code != tc.wantCode || (tc.wantType != "" && body["code"] != tc.wantType) {
			t.Errorf("move %s = %d %v, want %d %s", tc.slug, code, body, tc.wantCode, tc.wantType)
		}
	}

	// Amendment 1: the scoped refusal names both ways out, and stop_scopes
	// takes the first.
	_, refused := post("add-app-scoped")
	if fixes, _ := refused["fix_commands"].([]any); len(fixes) != 2 || fixes[1] != "gregale release stop add-app-scoped --env staging" {
		t.Fatalf("scoped refusal fix_commands = %v", refused["fix_commands"])
	}
	rec := e.Do(t, http.MethodPost, "/v1/projects/"+project.Slug+"/apps", api.AddProjectAppRequest{App: "add-app-scoped", StopScopes: true}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("move with stop_scopes = %d %s", rec.Code, rec.Body.String())
	}
}

func TestStopAppScope(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	store, acct := *e.Store(), *e.Acct()
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "stop-scope-web", Type: state.AppTypeApp, RAMMB: 256})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "staging", Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("c", 64)}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		scope    string
		wantCode int
		want     string
	}{
		{scope: "staging", wantCode: http.StatusOK, want: `"cancelled":1`},
		{scope: "staging", wantCode: http.StatusOK, want: `"cancelled":0`},
		{scope: "production", wantCode: http.StatusUnprocessableEntity, want: projectapps.CodeScopeProduction},
		{scope: "Bad_Scope", wantCode: http.StatusBadRequest},
	} {
		rec := e.Do(t, http.MethodPost, "/v1/apps/stop-scope-web/environments/"+tc.scope+"/stop", nil, nil)
		if rec.Code != tc.wantCode || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("stop %s = %d %s, want %d %s", tc.scope, rec.Code, rec.Body.String(), tc.wantCode, tc.want)
		}
	}
}
