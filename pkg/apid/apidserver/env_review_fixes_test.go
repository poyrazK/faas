package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261128195037 §1.3: a rollback never leaves a key in both kinds. A
// restored sealed value removes the key's plain variable, and a restored
// plain variable removes the key's sealed value.
func TestConfigRollbackKeepsOneKindPerKey(t *testing.T) {
	tests := []struct {
		name               string
		first, second      string
		firstBody, secBody any
		wantSecret         bool
	}{
		{"back to sealed", "/secrets/LOG_LEVEL", "/env/LOG_LEVEL", api.PutAppSecretRequest{Value: "debug"}, api.PutAppEnvRequest{Value: "info"}, true},
		{"back to plain", "/env/LOG_LEVEL", "/secrets/LOG_LEVEL", api.PutAppEnvRequest{Value: "info"}, api.PutAppSecretRequest{Value: "debug"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newConfigGuardFixture(t, "kind-rollback", true)
			target := f.write(http.MethodPut, tt.first+"?guard=false", tt.firstBody, http.StatusOK)
			f.write(http.MethodPut, tt.second+"?guard=false&replace_kind=true", tt.secBody, http.StatusOK)

			rec := f.e.Do(t, http.MethodPost, "/v1/apps/"+f.app.Slug+"/config/rollback", api.ConfigRollbackRequest{Revision: target.Revision}, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("rollback = %d %s", rec.Code, rec.Body.String())
			}
			if got := f.secretExists("LOG_LEVEL"); got != tt.wantSecret {
				t.Fatalf("sealed row exists = %v, want %v", got, tt.wantSecret)
			}
			if got := f.plainExists("LOG_LEVEL"); got == tt.wantSecret {
				t.Fatalf("plain row exists = %v, want %v", got, !tt.wantSecret)
			}
			// A removed sealed value is reported as removed, not "not restored".
			out := decodeRollback(t, rec.Body.Bytes())
			if !tt.wantSecret && (len(out.SecretsRemoved) != 1 || out.SecretsRemoved[0] != "LOG_LEVEL" || len(out.SecretsNotRestored) != 0) {
				t.Fatalf("rollback report = %+v, want LOG_LEVEL removed only", out)
			}
		})
	}
}

// ADR-20261128195037 §1.3: replacing a sealed value with a plain one revokes
// it like `env unset`: the revocation is audited as secret.deleted.
func TestEnvKeyKindReplaceRecordsRevocation(t *testing.T) {
	f := newConfigGuardFixture(t, "kind-revoke", true)
	f.write(http.MethodPut, "/secrets/API_URL?guard=false", api.PutAppSecretRequest{Value: "https://sealed"}, http.StatusOK)
	f.write(http.MethodPut, "/env/API_URL?guard=false&replace_kind=true", api.PutAppEnvRequest{Value: "https://plain"}, http.StatusOK)
	if f.secretExists("API_URL") || !f.plainExists("API_URL") {
		t.Fatal("the sealed value was not replaced by the plain one")
	}
	rec := f.e.Do(t, http.MethodGet, "/v1/audit-events?kind_prefix=secret.deleted", nil, nil)
	var list api.ListAuditEventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("list audit events: %d %s", rec.Code, rec.Body)
	}
	for _, ev := range list.Events {
		if strings.Contains(string(ev.Data), "API_URL") {
			return
		}
	}
	t.Fatalf("no secret.deleted event for the replaced key: %+v", list.Events)
}

// ADR-20261128195037 §2: purge_history=true on a key already removed still
// purges its retained values, so a leaked value removed earlier can be
// destroyed afterwards.
func TestSecretPurgeOfRemovedKey(t *testing.T) {
	f := newConfigGuardFixture(t, "cfg-secret-purge-removed", true)
	f.write(http.MethodPut, "/secrets/LEAKED?guard=false", api.PutAppSecretRequest{Value: "leak_one"}, http.StatusOK)
	f.write(http.MethodPut, "/secrets/LEAKED?guard=false", api.PutAppSecretRequest{Value: "leak_two"}, http.StatusOK)
	f.write(http.MethodDelete, "/secrets/LEAKED?guard=false", nil, http.StatusNoContent)
	var versions state.SecretVersionStore = *f.e.Store()
	list, err := versions.ListAppSecretVersions(context.Background(), f.app.AccountID, f.app.ID, "default", "LEAKED")
	if err != nil || len(list) == 0 {
		t.Fatalf("versions after delete = %d, %v; want some retained", len(list), err)
	}

	f.write(http.MethodDelete, "/secrets/LEAKED?guard=false&purge_history=true", nil, http.StatusNoContent)
	list, err = versions.ListAppSecretVersions(context.Background(), f.app.AccountID, f.app.ID, "default", "LEAKED")
	if err != nil || len(list) != 0 {
		t.Fatalf("versions after purge = %d, %v; want 0", len(list), err)
	}
	// Without purge_history, deleting a key that is not set is still refused.
	rec := f.e.Do(t, http.MethodDelete, "/v1/apps/"+f.app.Slug+"/secrets/NEVER_SET?guard=false", nil, nil)
	if got := decodeProblem(t, rec.Body.Bytes()).Code; got != "secret_not_found" {
		t.Fatalf("delete of an unknown key = %d %s, want secret_not_found", rec.Code, rec.Body.String())
	}
}

// ADR-20261128195037 §3.1: env exec sets what the app sees at runtime: the
// project environment's configuration, then the app's default-scope plain
// values, then the scope's own values over them.
func TestEnvExecIncludesProjectEnvironmentConfig(t *testing.T) {
	env := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	store := *env.Store()
	acct := *env.Acct()
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "exec-shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "exec-api", WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if rec := env.Do(t, http.MethodPut, "/v1/projects/"+project.Slug+"/environments/staging/config",
		api.UpdateProjectEnvironmentConfigRequest{Values: json.RawMessage(`{"FEATURE":"on","REGION":"eu","region":"doc-only"}`)}, nil); rec.Code != http.StatusOK {
		t.Fatalf("project config = %d %s", rec.Code, rec.Body.String())
	}
	// Default-scope plain values layer under every scope (ADR-090 D4).
	for k, v := range map[string]string{"PORT": "8080", "REGION": "default-region"} {
		if err := store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "default", k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.UpsertAppEnvInScope(ctx, acct.ID, app.ID, "staging", "REGION", "us"); err != nil {
		t.Fatal(err)
	}
	(*env.S()).SetEnvExecForTest(&fakeEnvExec{})
	sid := uuid.NewString()
	if _, err := store.CreateSession(ctx, sid, acct.ID, "192.0.2.42", "env-exec-test"); err != nil {
		t.Fatal(err)
	}
	token, err := (*(*env.S()).Sessions()).IssueWithSessionAndBindingHashAndStepUp(sid, acct.ID, "", time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/apps/exec-api/env/exec?scope=staging", nil)
	req.AddCookie(&http.Cookie{Name: apidserver.SessionCookie, Value: token})
	rec := httptest.NewRecorder()
	(*env.H()).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("env exec = %d %s", rec.Code, rec.Body)
	}
	var out api.EnvExecResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"FEATURE": "on", "PORT": "8080", "REGION": "us", "API_TOKEN": "tok-staging", "LOG_LEVEL": "sealed-wins"}
	if len(out.Variables) != len(want) {
		t.Fatalf("variables = %v, want %v", out.Variables, want)
	}
	for k, v := range want {
		if out.Variables[k] != v {
			t.Fatalf("variables = %v, want %v", out.Variables, want)
		}
	}
}
