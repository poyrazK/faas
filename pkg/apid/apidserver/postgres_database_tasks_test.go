package apidserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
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
// An admitted task carries its own sealed login; a refused one issues none,
// so a task in progress keeps its password.
func TestPostgresDatabaseTaskAdmission(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "orders-app", 9120)
	catalog, provider, databaseID := configurePostgresDatabaseTasks(t, env)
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
	if issued := provider.issuedModes(); len(issued) != 1 || issued[0] != api.PostgresTaskSQLRead {
		t.Fatalf("issued logins = %v, want one read login", issued)
	}
	if sealed, ok := env.store.PostgresDatabaseTaskSealedLoginForTest(created.ID); !ok || string(sealed) != "sealed:"+created.ID+":console-1" {
		t.Fatalf("sealed login = %q, %v; want the task's own", sealed, ok)
	}
	if stored, err := env.store.PostgresDatabaseTaskByID(t.Context(), env.acctID, databaseID, created.ID); err != nil || stored.LoginIssuedAt == nil {
		t.Fatalf("stored task = %+v, %v; want a login issue time", stored, err)
	}
	if strings.Contains(rec.Body.String(), "console-1") || strings.Contains(rec.Body.String(), "sealed:") {
		t.Fatal("response carries the login")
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

	if issued := provider.issuedModes(); len(issued) != 1 {
		t.Fatalf("a refused task issued a login, cutting off the running one: %v", issued)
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

// databaseTaskTestProvider is the source-ref test backend with read-only
// access and console logins, as the Neon and native backends have.
type databaseTaskTestProvider struct {
	sourceRefManagedPostgresProvider
	mu       sync.Mutex
	issued   []managedpostgres.ConsoleLoginRequest
	disabled []managedpostgres.ConsoleLoginRequest
	issueErr error
}

func (p *databaseTaskTestProvider) Capabilities() managedpostgres.Capabilities {
	capabilities := p.sourceRefManagedPostgresProvider.Capabilities()
	capabilities.CredentialAccess = append(capabilities.CredentialAccess, managedpostgres.CredentialReadOnly)
	return capabilities
}

func (p *databaseTaskTestProvider) IssueConsoleLogin(ctx context.Context, request managedpostgres.ConsoleLoginRequest) (managedpostgres.CredentialMaterial, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.issueErr != nil {
		return managedpostgres.CredentialMaterial{}, p.issueErr
	}
	p.issued = append(p.issued, request)
	material, err := p.sourceRefManagedPostgresProvider.IssueCredentials(ctx, managedpostgres.CredentialRequest{Access: managedpostgres.CredentialMigration})
	material.Password = "console-" + strconv.Itoa(len(p.issued))
	return material, err
}

func (p *databaseTaskTestProvider) DisableConsoleLogin(_ context.Context, request managedpostgres.ConsoleLoginRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.disabled = append(p.disabled, request)
	return nil
}

func (p *databaseTaskTestProvider) issuedModes() []api.PostgresTaskSQLMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return consoleLoginModes(p.issued)
}

func (p *databaseTaskTestProvider) disabledModes() []api.PostgresTaskSQLMode {
	p.mu.Lock()
	defer p.mu.Unlock()
	return consoleLoginModes(p.disabled)
}

func consoleLoginModes(requests []managedpostgres.ConsoleLoginRequest) []api.PostgresTaskSQLMode {
	modes := make([]api.PostgresTaskSQLMode, 0, len(requests))
	for _, request := range requests {
		modes = append(modes, request.Mode)
	}
	return modes
}

// databaseTaskTestSealer seals a login as its task and password, so a test
// can tell whose login a task holds.
type databaseTaskTestSealer struct{}

func (databaseTaskTestSealer) SealCredential(_ context.Context, binding managedpostgres.Binding, material managedpostgres.CredentialMaterial) (managedpostgres.SealedCredential, error) {
	if binding.EnvironmentKey != api.PostgresDatabaseTaskEnvKey {
		return managedpostgres.SealedCredential{}, managedpostgres.ErrInvalid
	}
	return managedpostgres.SealedCredential{Ciphertext: []byte("sealed:" + binding.ID + ":" + material.Password)}, nil
}

// configurePostgresDatabaseTasks wires managed PostgreSQL with a backend that
// issues console logins, and turns database tasks on.
func configurePostgresDatabaseTasks(t *testing.T, env sourceRefTestEnv) (*managedpostgres.MemoryStore, *databaseTaskTestProvider, string) {
	t.Helper()
	provider := &databaseTaskTestProvider{}
	catalog, _, service, databaseID := configureManagedPostgresWithProvider(t, env, provider)
	service.SetConsoleLoginSealer(databaseTaskTestSealer{})
	return catalog, provider, databaseID
}

func postgresDatabaseTaskRequest(mode api.PostgresTaskSQLMode) api.CreatePostgresDatabaseTaskRequest {
	script := []byte("select 1")
	digest := sha256.Sum256(script)
	return api.CreatePostgresDatabaseTaskRequest{Mode: mode, ScriptSHA256: hex.EncodeToString(digest[:]), ScriptBytes: len(script)}
}

// A backend that cannot issue console logins cannot run database tasks
// (ADR-20261204214006 §4): 501, and nothing is recorded.
func TestPostgresDatabaseTaskUnsupportedBackend(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "orders-app", 9121)
	_, _, service, databaseID := configureManagedPostgresWithProvider(t, env, sourceRefManagedPostgresProvider{})
	service.SetConsoleLoginSealer(databaseTaskTestSealer{})
	env.srv.SeedPlatformFlag(platformflags.PostgresDatabaseTasks, platformflags.Definition{Enabled: true, Default: true})
	for range 2 {
		rec := env.post(t, "/v1/postgres/databases/"+databaseID+"/tasks", postgresDatabaseTaskRequest(api.PostgresTaskSQLRead))
		if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), api.CodePostgresDatabaseTaskUnsupported) {
			t.Fatalf("unsupported backend: %d %s", rec.Code, rec.Body)
		}
	}
}

// A login that cannot be issued records no task, so it holds no slot.
func TestPostgresDatabaseTaskLoginFailureRecordsNothing(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "orders-app", 9122)
	_, provider, databaseID := configurePostgresDatabaseTasks(t, env)
	env.srv.SeedPlatformFlag(platformflags.PostgresDatabaseTasks, platformflags.Definition{Enabled: true, Default: true})
	path := "/v1/postgres/databases/" + databaseID + "/tasks"
	provider.issueErr = managedpostgres.ErrUnavailable
	rec := env.post(t, path, postgresDatabaseTaskRequest(api.PostgresTaskSQLRead))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "managed_postgres_unavailable") {
		t.Fatalf("login unavailable: %d %s", rec.Code, rec.Body)
	}
	provider.issueErr = nil
	if rec := env.post(t, path, postgresDatabaseTaskRequest(api.PostgresTaskSQLRead)); rec.Code != http.StatusCreated {
		t.Fatalf("after the provider recovers: %d %s", rec.Code, rec.Body)
	}
}

// The sweep turns off the login of every ended task once
// (ADR-20261204214006 §4). A task whose password a later task's login
// already replaced is only recorded: turning the login off would cut off
// the later task, which turns it off when it ends.
func TestPostgresDatabaseTaskLoginSweep(t *testing.T) {
	env := newSourceRefTestServer(t, api.PlanPro, "orders-app", 9123)
	_, provider, databaseID := configurePostgresDatabaseTasks(t, env)
	env.srv.SeedPlatformFlag(platformflags.PostgresDatabaseTasks, platformflags.Definition{Enabled: true, Default: true})
	acct, err := env.store.AccountByID(t.Context(), env.acctID)
	if err != nil {
		t.Fatal(err)
	}
	verifiedAt := time.Now().UTC()
	acct.EmailVerifiedAt = &verifiedAt
	create := func(mode api.PostgresTaskSQLMode) string {
		t.Helper()
		rec := callPostgresDatabaseTask(t, env, acct, databaseID, postgresDatabaseTaskRequest(mode), api.ScopeDataRead, api.ScopeManagedPostgresManage)
		var created api.PostgresDatabaseTaskResponse
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil {
			t.Fatalf("create %s: %d %s", mode, rec.Code, rec.Body)
		}
		return created.ID
	}
	end := func(id string, status state.PostgresDatabaseTaskStatus) {
		t.Helper()
		if err := env.store.EndPostgresDatabaseTaskForTest(id, status); err != nil {
			t.Fatal(err)
		}
	}
	sweep := func() {
		t.Helper()
		if err := env.srv.sweepPostgresDatabaseTaskLogins(t.Context(), env.store); err != nil {
			t.Fatalf("sweep: %v", err)
		}
	}
	loginOff := func(id string) bool {
		t.Helper()
		task, err := env.store.PostgresDatabaseTaskByID(t.Context(), env.acctID, databaseID, id)
		if err != nil {
			t.Fatal(err)
		}
		_, sealed := env.store.PostgresDatabaseTaskSealedLoginForTest(id)
		if (task.LoginDisabledAt != nil) == sealed {
			t.Fatalf("task %s: disabled at %v but sealed login kept = %v", id, task.LoginDisabledAt, sealed)
		}
		return task.LoginDisabledAt != nil
	}

	first := create(api.PostgresTaskSQLWrite)
	sweep()
	if disabled := provider.disabledModes(); len(disabled) != 0 || loginOff(first) {
		t.Fatalf("a running task's login was turned off: %v", disabled)
	}

	end(first, state.PostgresDatabaseTaskFailed)
	second := create(api.PostgresTaskSQLWrite)
	sweep()
	if disabled := provider.disabledModes(); len(disabled) != 0 {
		t.Fatalf("the sweep turned off a login a running task holds: %v", disabled)
	}
	if !loginOff(first) || loginOff(second) {
		t.Fatal("want the replaced login recorded off and the running task's kept")
	}

	end(second, state.PostgresDatabaseTaskSucceeded)
	sweep()
	sweep()
	if disabled := provider.disabledModes(); len(disabled) != 1 || disabled[0] != api.PostgresTaskSQLWrite || !loginOff(second) {
		t.Fatalf("disabled = %v, want the write login turned off once", disabled)
	}

	third := create(api.PostgresTaskSQLRead)
	end(third, state.PostgresDatabaseTaskCancelled)
	sweep()
	if disabled := provider.disabledModes(); len(disabled) != 2 || disabled[1] != api.PostgresTaskSQLRead || !loginOff(third) {
		t.Fatalf("disabled = %v, want the read login turned off", disabled)
	}
}
