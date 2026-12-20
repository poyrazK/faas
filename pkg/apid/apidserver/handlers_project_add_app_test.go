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
}
