//go:build !no_pg

package apidserver_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/postgresschema"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestMCPBrowserPromotionApprovalChecksReviewedSchema(t *testing.T) {
	for _, tc := range []struct {
		name, changedType, code, summary string
		status                           int
		company, removeBinding           bool
	}{
		{"drift after opening", "text", "postgres_schema_drift", "Schema drift affected 1 database.", http.StatusConflict, false, false},
		{"catalog outage on a company review", "", "postgres_schema_evidence_unavailable", "Gregale could not verify the schema for 1 database.", http.StatusServiceUnavailable, true, false},
		{"binding removed after opening", "bigint", "postgres_schema_inventory_mismatch", "The destination lost bindings to 1 database in the reviewed manifest.", http.StatusConflict, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			srv, store := apidserver.NewCLIAuthTestServerForTest(t)
			created, err := store.CreateAccountWithPersonalOrg(ctx, state.CreateAccountWithPersonalOrgParams{
				Email: "schema-reviewer@example.com", Plan: api.PlanPro,
			})
			if err != nil {
				t.Fatal(err)
			}
			account, org := created.Account, created.PersonalOrg
			const target = "release"
			const projectPath = "/projects/shop/environments/" + target + "/"
			prefix, projectOrgID := "/v1"+projectPath, ""
			if tc.company {
				org, err = store.CreateOrg(ctx, state.Org{Slug: "schema-team", Name: "Schema Team", Plan: api.PlanPro})
				if err != nil {
					t.Fatal(err)
				}
				if err := store.AddOrgMember(ctx, org.ID, account.ID, state.OrgRoleOwner, nil); err != nil {
					t.Fatal(err)
				}
				prefix, projectOrgID = "/v1/orgs/"+org.Slug+projectPath, org.ID
			}
			project, err := store.CreateProject(ctx, state.Project{
				ID: uuid.NewString(), AccountID: account.ID, OrgID: projectOrgID, Slug: "shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose,
			})
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{
				AccountID: account.ID, OrgID: projectOrgID, ProjectID: project.ID, Slug: "shop-api", WorkloadName: "api",
				Type: state.AppTypeApp, Status: state.AppActive,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: account.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
				t.Fatal(err)
			}
			destination, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{
				ID: uuid.NewString(), AccountID: account.ID, ProjectID: project.ID, Slug: target, Protected: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, scope := range []string{"staging", target} {
				deployment, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: scope, SourceSHA256: scope, Status: state.DeployPending})
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SetDeploymentRootfs(ctx, deployment.ID, "/rootfs/"+scope, "apps/"+scope+".ext4", 42); err != nil {
					t.Fatal(err)
				}
				if err := store.MarkDeploymentLive(ctx, deployment.ID); err != nil {
					t.Fatal(err)
				}
			}
			provider := &restoreDrillAPIProvider{schemaColumnType: "bigint"}
			service, bindings, database, removeBinding := newBrowserReviewSchemaDatabase(t, provider, org.ID, account.ID, app.ID, target)
			srv.SetManagedPostgresForTest(service, bindings)
			manifest := api.ProjectPromotionPostgresSchemaManifest{
				SchemaVersion: 1, ProjectID: project.ID, EnvironmentID: destination.ID,
				Databases: []api.ProjectPromotionPostgresSchemaBaseline{{DatabaseID: database, SHA256: postgresschema.Digest([]postgresschema.Object{
					{ObjectKey: postgresschema.ObjectKey{Kind: "relation", Relation: "orders"}, Definition: "r"},
					{ObjectKey: postgresschema.ObjectKey{Kind: "column", Relation: "orders", Name: "id"}, Definition: "bigint"},
				})}},
			}

			token, hash, err := api.GenerateAPIKey()
			if err != nil {
				t.Fatal(err)
			}
			scopes := []string{api.ScopeAppsRead, api.ScopeDeployWrite, api.ScopeManagedPostgresRead}
			if tc.company {
				_, err = store.CreateOrgAPIKey(ctx, org.ID, account.ID, hash, "schema-review", scopes, nil)
			} else {
				_, err = store.CreateAPIKey(ctx, account.ID, hash, "schema-review", scopes)
			}
			if err != nil {
				t.Fatal(err)
			}
			apiCall := func(method, path string, input any) *httptest.ResponseRecorder {
				t.Helper()
				payload, err := json.Marshal(input)
				if err != nil {
					t.Fatal(err)
				}
				r := httptest.NewRequest(method, prefix+path, bytes.NewReader(payload))
				r.Header.Set("Authorization", "Bearer "+token)
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, r)
				return w
			}
			raw, err := json.Marshal(manifest)
			if err != nil {
				t.Fatal(err)
			}
			query := url.Values{"from": {"staging"}, "postgres_schema_baselines": {string(raw)}}
			w := apiCall(http.MethodGet, "promotion-preview?"+query.Encode(), nil)
			var preview api.ProjectEnvironmentPromotionPreviewResponse
			if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || w.Code != http.StatusOK ||
				!preview.CanPromote || !preview.PostgresSchema.Matches(manifest) {
				t.Fatalf("schema preview=%d %s (%v)", w.Code, w.Body, err)
			}
			w = apiCall(http.MethodPost, "approval-requests", api.BrowserPromotionApprovalRequest{
				PromotionToken: preview.PromotionToken, Reason: "Review the current destination schema",
			})
			var review api.BrowserPromotionApprovalResponse
			if err := json.Unmarshal(w.Body.Bytes(), &review); err != nil || w.Code != http.StatusCreated {
				t.Fatalf("schema review request=%d %s (%v)", w.Code, w.Body, err)
			}

			session := srv.IssueBrowserSessionCookieForTest(t, account.Email)
			getReview := func() *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, review.ReviewURL, nil)
				r.AddCookie(session)
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, r)
				return w
			}
			checkPassingReview := func(page *httptest.ResponseRecorder) (*http.Cookie, string) {
				t.Helper()
				html := page.Body.String()
				if page.Code != http.StatusOK || page.Header().Get("Cache-Control") != "no-store" ||
					!strings.Contains(html, "PostgreSQL schema evidence") || !strings.Contains(html, manifest.Fingerprint()) ||
					!strings.Contains(html, "postgres_schema_matches_baselines") || strings.Contains(html, database) ||
					strings.Contains(html, manifest.Databases[0].SHA256) || strings.Contains(html, review.ExchangeCode) {
					t.Fatalf("passing schema review=%d %s", page.Code, html)
				}
				csrf := regexp.MustCompile(`name="csrf_token" value="([^"]+)"`).FindStringSubmatch(html)
				if len(csrf) == 2 {
					for _, cookie := range page.Result().Cookies() {
						if cookie.Name == middleware.CookieNameAuthenticated {
							return cookie, csrf[1]
						}
					}
				}
				t.Fatal("passing review lacks an authenticated form")
				return nil, ""
			}
			submit := func(cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
				form := url.Values{"approval": {review.Ticket}, "csrf_token": {csrf}}
				r := httptest.NewRequest(http.MethodPost, "/cli-auth", strings.NewReader(form.Encode()))
				r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				r.AddCookie(session)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				srv.ServeHTTP(w, r)
				return w
			}
			cookie, csrf := checkPassingReview(getReview())
			provider.schemaColumnType = tc.changedType
			if tc.removeBinding {
				removeBinding()
			}
			w = submit(cookie, csrf)
			html := w.Body.String()
			if w.Code != tc.status || !strings.Contains(html, tc.code) || !strings.Contains(html, tc.summary) ||
				!strings.Contains(html, manifest.Fingerprint()) || strings.Contains(html, database) ||
				strings.Contains(html, "Approve this promotion") || strings.Contains(html, review.ExchangeCode) {
				t.Fatalf("blocked schema review=%d %s", w.Code, html)
			}
			exchange := api.BrowserPromotionApprovalExchange{Ticket: review.Ticket, ExchangeCode: review.ExchangeCode}
			pending := apiCall(http.MethodPost, "approval-requests/exchange", exchange)
			var problem api.Problem
			if err := json.Unmarshal(pending.Body.Bytes(), &problem); err != nil || pending.Code != http.StatusNotFound ||
				problem.Code != api.CodeBrowserApprovalPending {
				t.Fatalf("blocked submit claimed the review: %d %s (%v)", pending.Code, pending.Body, err)
			}
			if tc.status == http.StatusConflict {
				if !strings.Contains(html, "Ask the agent for a new plan") || strings.Contains(html, "Reload review") {
					t.Fatalf("drift did not require fresh review: %s", html)
				}
				return
			}
			if !strings.Contains(html, "Reload review") || !strings.Contains(html, "/cli-auth?approval="+url.QueryEscape(review.Ticket)) {
				t.Fatalf("outage did not preserve the same review link: %s", html)
			}

			provider.schemaColumnType = "bigint"
			cookie, csrf = checkPassingReview(getReview())
			if approved := submit(cookie, csrf); approved.Code != http.StatusOK || !strings.Contains(approved.Body.String(), "You approved this exact promotion") {
				t.Fatalf("review did not recover on the same link: %d %s", approved.Code, approved.Body)
			}
			provider.schemaColumnType = ""
			blocked := apiCall(http.MethodPost, "approval-requests/exchange", exchange)
			problem = api.Problem{}
			if err := json.Unmarshal(blocked.Body.Bytes(), &problem); err != nil ||
				blocked.Code != http.StatusServiceUnavailable || problem.Code != api.CodePromotionPostgresSchemaUnavailable ||
				problem.Retryable == nil || !*problem.Retryable || strings.Contains(blocked.Body.String(), "approval_token") {
				t.Fatalf("schema exchange outage=%d %s (%v)", blocked.Code, blocked.Body, err)
			}
			provider.schemaColumnType = "bigint"
			accepted := apiCall(http.MethodPost, "approval-requests/exchange", exchange)
			var approval api.ProjectEnvironmentApprovalResponse
			if err := json.Unmarshal(accepted.Body.Bytes(), &approval); err != nil || accepted.Code != http.StatusOK || approval.ApprovalToken == "" {
				t.Fatalf("exchange did not recover the original review: %d %s (%v)", accepted.Code, accepted.Body, err)
			}
		})
	}
}

func newBrowserReviewSchemaDatabase(t *testing.T, provider *restoreDrillAPIProvider, orgID, accountID, appID, scope string) (*managedpostgres.Service, *managedpostgres.BindingService, string, func()) {
	t.Helper()
	return newBoundSchemaDatabase(t, provider, orgID, accountID, appID, scope, managedpostgres.CredentialReadWrite)
}

func newBoundSchemaDatabase(t *testing.T, provider managedpostgres.Provider, orgID, accountID, appID, scope string, access managedpostgres.CredentialAccess) (*managedpostgres.Service, *managedpostgres.BindingService, string, func()) {
	t.Helper()
	registry, err := managedpostgres.NewRegistry(managedpostgres.Config{
		DefaultRegion: "us-east-1", Defaults: map[string]string{"us-east-1": "fixture"}, MaxDatabasesPerAccount: 3,
		Backends: []managedpostgres.BackendConfig{{ID: "fixture", Driver: "fixture", Region: "us-east-1", Namespace: "test"}},
	}, func(string) string { return "" }, map[string]managedpostgres.Factory{
		"fixture": func(managedpostgres.BackendConfig, func(string) string) (managedpostgres.Provider, error) {
			return provider, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	catalog := managedpostgres.NewMemoryStore()
	service, err := managedpostgres.NewService(registry, catalog, managedpostgres.ServiceOptions{ProvisioningEnabled: func() bool { return true }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := managedpostgres.WithOwnership(t.Context(), orgID, accountID)
	database, err := service.Create(ctx, managedpostgres.CreateRequest{
		AccountID: accountID, Name: "orders", Spec: graceTestSpec(managedpostgres.ClassDevelopment),
	})
	if err != nil || database.State != managedpostgres.StateReady {
		t.Fatalf("create fixture database: %s (%v)", database.State, err)
	}
	now := time.Now().UTC()
	binding := managedpostgres.Binding{
		ID: uuid.NewString(), AccountID: accountID, AppID: appID, DatabaseID: database.ID, Scope: scope,
		EnvironmentKey: "DATABASE_URL", Access: access, State: managedpostgres.BindingStateProvisioning,
		CredentialGeneration: 1, CreatedAt: now, UpdatedAt: now,
	}
	if _, _, err := catalog.ReserveBinding(ctx, binding); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.ClaimBinding(ctx, accountID, binding.ID, "provision", managedpostgres.BindingStateProvisioning, now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.FinishBindingProvision(ctx, binding.ID, "provision", "provider-identity", "credential-reference", now); err != nil {
		t.Fatal(err)
	}
	bindings, err := managedpostgres.NewBindingService(registry, catalog, catalog, customRolesAPISink{}, managedpostgres.BindingServiceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	removeBinding := func() {
		t.Helper()
		now := time.Now().UTC()
		if _, err := catalog.ClaimBinding(ctx, accountID, binding.ID, "delete", managedpostgres.BindingStateDeleting, now, now.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		if _, err := catalog.FinishBindingDelete(ctx, binding.ID, "delete", now); err != nil {
			t.Fatal(err)
		}
	}
	return service, bindings, database.ID, removeBinding
}
