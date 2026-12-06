package apidserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestPostgresDatabaseTaskAdmission covers ADR-20261204214006 admission: the
// flag hides the routes, a read task returns a one-time attach credential,
// write mode needs postgres:manage and a verified email, the database must be
// ready, one task runs per database, and a bound database is refused. The
// interactive app-task boot gate stays off: database tasks do not depend on it.
func TestPostgresDatabaseTaskAdmission(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "orders-app", 9120)
	catalog, _, databaseID := configureSourceRefManagedPostgres(t, env)
	tasksPath := "/v1/postgres/databases/" + databaseID + "/tasks"
	script := []byte("select 1")
	digest := sha256.Sum256(script)
	read := api.CreatePostgresDatabaseTaskRequest{Mode: api.PostgresTaskSQLRead, ScriptSHA256: hex.EncodeToString(digest[:]), ScriptBytes: len(script)}

	env.srv.SeedPlatformFlag(platformflags.PostgresDatabaseTasks, platformflags.Definition{Enabled: false})
	if rec := env.post(t, tasksPath, read); rec.Code != http.StatusNotFound {
		t.Fatalf("flag off: %d %s", rec.Code, rec.Body)
	}
	env.srv.SeedPlatformFlag(platformflags.PostgresDatabaseTasks, platformflags.Definition{Enabled: true, Default: true})

	rec := env.post(t, tasksPath, api.CreatePostgresDatabaseTaskRequest{Mode: api.PostgresTaskSQLRead, ScriptSHA256: "abc", ScriptBytes: 8})
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad digest: %d %s", rec.Code, rec.Body)
	}

	acct, err := env.store.AccountByID(t.Context(), env.acctID)
	if err != nil {
		t.Fatal(err)
	}
	write := read
	write.Mode = api.PostgresTaskSQLWrite
	rec = callPostgresDatabaseTask(t, env, acct, databaseID, write, api.ScopeDataRead)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "postgres:manage") {
		t.Fatalf("write without postgres:manage: %d %s", rec.Code, rec.Body)
	}
	unverified := acct
	unverified.EmailVerifiedAt = nil
	rec = callPostgresDatabaseTask(t, env, unverified, databaseID, write, api.ScopeDataRead, api.ScopeManagedPostgresManage)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodeEmailVerificationRequired) {
		t.Fatalf("write with an unverified email: %d %s", rec.Code, rec.Body)
	}
	verified := acct
	verifiedAt := time.Now().UTC()
	verified.EmailVerifiedAt = &verifiedAt

	pending := postgresDatabaseTaskPendingDatabase(t, catalog, env.acctID, databaseID)
	rec = env.post(t, "/v1/postgres/databases/"+pending+"/tasks", read)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodePostgresDatabaseNotReady) {
		t.Fatalf("provisioning database: %d %s", rec.Code, rec.Body)
	}

	rec = env.post(t, tasksPath, read)
	var created api.PostgresDatabaseTaskResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if created.Status != string(state.PostgresDatabaseTaskQueued) || created.MaxRows != api.PostgresDatabaseTaskDefaultRows ||
		created.TimeoutSeconds != api.PostgresDatabaseTaskReadTimeoutSeconds || created.ScriptSHA256 != read.ScriptSHA256 {
		t.Fatalf("created task = %+v", created)
	}
	if created.Attach == nil || created.Attach.Token == "" || created.Attach.Path != api.PostgresDatabaseTaskAttachPath(databaseID, created.ID) {
		t.Fatalf("attach = %+v", created.Attach)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	if strings.Contains(rec.Body.String(), string(script)) {
		t.Fatal("response carries the script")
	}

	got := getPostgresDatabaseTaskRoute(t, env, tasksPath+"/"+created.ID)
	var fetched api.PostgresDatabaseTaskResponse
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &fetched) != nil || fetched.ID != created.ID || fetched.Attach != nil {
		t.Fatalf("get: %d %s", got.Code, got.Body)
	}
	if got := getPostgresDatabaseTaskRoute(t, env, tasksPath+"/"+uuid.NewString()); got.Code != http.StatusNotFound {
		t.Fatalf("get missing: %d %s", got.Code, got.Body)
	}

	rec = env.post(t, tasksPath, read)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodePostgresDatabaseTaskActive) {
		t.Fatalf("second task: %d %s", rec.Code, rec.Body)
	}
	// A verified postgres:manage caller passes every write-mode check and
	// reaches the one-task-per-database refusal.
	rec = callPostgresDatabaseTask(t, env, verified, databaseID, write, api.ScopeDataRead, api.ScopeManagedPostgresManage)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodePostgresDatabaseTaskActive) {
		t.Fatalf("verified write while a task is active: %d %s", rec.Code, rec.Body)
	}

	now := time.Now().UTC()
	if _, _, err := catalog.ReserveBinding(context.Background(), managedpostgres.Binding{
		ID: uuid.NewString(), AccountID: env.acctID, DatabaseID: databaseID, AppID: env.appID, Scope: "default",
		EnvironmentKey: "DATABASE_URL", Access: managedpostgres.CredentialReadWrite, CredentialGeneration: 1,
		State: managedpostgres.BindingStateProvisioning, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	rec = env.post(t, tasksPath, read)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodePostgresDatabaseBound) ||
		!strings.Contains(rec.Body.String(), "orders-app") {
		t.Fatalf("bound database: %d %s", rec.Code, rec.Body)
	}
}

// postgresDatabaseTaskPendingDatabase reserves a second database of the
// account that stays provisioning.
func postgresDatabaseTaskPendingDatabase(t *testing.T, catalog *managedpostgres.MemoryStore, accountID, readyID string) string {
	t.Helper()
	ctx := context.Background()
	ready, err := catalog.Get(ctx, accountID, readyID)
	if err != nil {
		t.Fatal(err)
	}
	pending := ready
	pending.ID, pending.Name, pending.State, pending.ProviderResourceID = uuid.NewString(), "pending", managedpostgres.StateProvisioning, ""
	pending, _, err = catalog.Reserve(ctx, pending, 10)
	if err != nil {
		t.Fatalf("reserve provisioning database: %v", err)
	}
	return pending.ID
}

// callPostgresDatabaseTask calls the create handler directly as an API key
// with scopes, past the route's own scope check.
func callPostgresDatabaseTask(t *testing.T, env sourceRefTestEnv, acct state.Account, databaseID string, body api.CreatePostgresDatabaseTaskRequest, scopes ...string) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/postgres/databases/"+databaseID+"/tasks", bytes.NewReader(raw))
	req = req.WithContext(withKeyScopes(req.Context(), acct, scopes...))
	req.SetPathValue("id", databaseID)
	rec := httptest.NewRecorder()
	env.srv.createPostgresDatabaseTask(rec, req, acct)
	return rec
}

func getPostgresDatabaseTaskRoute(t *testing.T, env sourceRefTestEnv, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+env.key)
	rec := httptest.NewRecorder()
	env.h.ServeHTTP(rec, req)
	return rec
}
