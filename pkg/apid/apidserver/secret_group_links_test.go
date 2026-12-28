// adr: 20261130214124
package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A personal group links into the caller's own projects and apps, not into
// an organization's resources that share the namespace; conflicting keys and
// deleting a linked group are refused.
func TestPersonalSecretGroupLinks(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, acct, ctx := *e.Store(), *e.Acct(), t.Context()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "links-project"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "links-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := store.CreateOrg(ctx, state.Org{Slug: "links-legacy", Name: "Links Legacy", Plan: api.PlanPro})
	if err != nil {
		t.Fatal(err)
	}
	orgApp, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, OrgID: legacy.ID, Slug: "links-org-app", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	recipient := identity.Recipient()
	for _, name := range []string{"shared", "other"} {
		if rec := e.Do(t, http.MethodPost, "/v1/secret-groups", api.CreateSecretGroupRequest{Name: name}, nil); rec.Code != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, rec.Code, rec.Body)
		}
		// Values are seeded in the store: Setup configures no sealing key.
		if _, err := store.SetSecretGroupValue(ctx, name, state.SecretGroupValue{AccountID: acct.ID, Key: "API_TOKEN",
			Ciphertext: []byte("sealed-" + name), Kid: recipient.String(), ValueHash: name}, 10); err != nil {
			t.Fatal(err)
		}
	}
	base := "/v1/secret-groups/shared/links"
	toEnv := api.CreateSecretGroupLinkRequest{Project: project.Slug, Environment: "production"}
	rec := e.Do(t, http.MethodPost, base, toEnv, nil)
	var link api.SecretGroupLink
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &link) != nil || link.Target != api.SecretGroupTargetEnvironment || link.Project != project.Slug {
		t.Fatalf("link environment = %d %s", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, base, toEnv, nil); rec.Code != http.StatusOK {
		t.Fatalf("relink = %d %s, want 200 with the existing link", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, base, api.CreateSecretGroupLinkRequest{App: app.Slug}, nil); rec.Code != http.StatusCreated {
		t.Fatalf("link app = %d %s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodPost, base, api.CreateSecretGroupLinkRequest{App: orgApp.Slug}, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("personal group into an organization's app = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodPost, base, api.CreateSecretGroupLinkRequest{Project: project.Slug}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("project without environment = %d %s, want 400", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodPost, "/v1/secret-groups/other/links", toEnv, nil)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || problem.Code != api.CodeSecretGroupKeyConflict {
		t.Fatalf("overlapping link = %d %s, want 409 %s", rec.Code, rec.Body, api.CodeSecretGroupKeyConflict)
	}

	rec = e.Do(t, http.MethodGet, base, nil, nil)
	var list api.SecretGroupLinksResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Links) != 2 || list.Limit != 100 {
		t.Fatalf("links = %d %s", rec.Code, rec.Body)
	}
	rec = e.Do(t, http.MethodDelete, "/v1/secret-groups/shared", nil, nil)
	if problem := decodeProblem(t, rec.Body.Bytes()); rec.Code != http.StatusConflict || problem.Code != api.CodeSecretGroupLinked {
		t.Fatalf("delete linked group = %d %s, want 409 %s", rec.Code, rec.Body, api.CodeSecretGroupLinked)
	}
	for _, l := range list.Links {
		if rec := e.Do(t, http.MethodDelete, base+"/"+l.ID, nil, nil); rec.Code != http.StatusNoContent {
			t.Fatalf("unlink %s = %d %s", l.ID, rec.Code, rec.Body)
		}
	}
	if rec := e.Do(t, http.MethodDelete, base+"/"+link.ID, nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("second unlink = %d %s, want 404", rec.Code, rec.Body)
	}
	if rec := e.Do(t, http.MethodDelete, "/v1/secret-groups/shared", nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete unlinked group = %d %s", rec.Code, rec.Body)
	}
}
