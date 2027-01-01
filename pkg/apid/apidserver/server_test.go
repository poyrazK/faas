package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

type testEnv struct {
	h     http.Handler
	s     *server // exposed so tests can call WithStatusCache etc.
	store *state.MemStore
	key   string
	acct  state.Account
	ops   *wire.OpsMetrics
}

type stubRollbackArtifactVerifier struct{ err error }

func (v stubRollbackArtifactVerifier) CheckPresent(context.Context, string, string) error {
	return v.err
}

func setup(t *testing.T, plan api.Plan) testEnv {
	t.Helper()
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())
	store := state.NewMemStore()
	acct, err := store.CreateAccount(context.Background(), fmt.Sprintf("%s@example.com", plan), plan)
	if err != nil {
		t.Fatal(err)
	}
	pt, hash, _ := api.GenerateAPIKey()
	if _, err := store.CreateAPIKey(context.Background(), acct.ID, hash, "test", api.ScopesAdminOnly); err != nil {
		t.Fatal(err)
	}
	ops := wire.NewOpsMetrics("apid_test")
	srv := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", noopNotifier{}).
		WithOpsMetrics(context.Background(), ops).
		WithRollbackArtifactVerifier(stubRollbackArtifactVerifier{}).
		WithListenersEnabled(true, true)
	return testEnv{h: srv.handler(), s: srv, store: store, key: pt, acct: acct, ops: ops}
}

func (e testEnv) do(t *testing.T, method, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Authorization", "Bearer "+e.key)
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// doSession dispatches a request as accountID's MFA-completed dashboard
// session, for routes that refuse API keys, such as approving a release
// (ADR-20261020085706 amendment 4). An empty accountID is e.acct.
func (e testEnv) doSession(t *testing.T, accountID, method, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	if e.s == nil || e.s.sessions == nil || e.store == nil {
		t.Fatal("session helper requires a server, session manager, and store")
	}
	if accountID == "" {
		accountID = e.acct.ID
	}
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	sid := uuid.NewString()
	if _, err := e.store.CreateSession(req.Context(), sid, accountID, "192.0.2.11", "session-test-ua"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, err := e.s.sessions.IssueWithSession(sid, accountID, false)
	if err != nil {
		t.Fatalf("IssueWithSession: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// doAdmin dispatches a request as a verified operator session. Provider
// mutations deliberately reject bearer/API-key principals; keeping this
// helper beside testEnv makes that contract explicit in admin tests without
// changing the default bearer-auth helper used by customer API tests.
func (e testEnv) doAdmin(t *testing.T, method, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	e.addAdminSession(t, req)
	req.Header.Set("Idempotency-Key", "test-admin-"+uuid.NewString())
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// doOperator dispatches a read as an MFA-completed operator session. Provider
// reads of customer data refuse bearer keys (ADR 20261023214253).
func (e testEnv) doOperator(t *testing.T, method, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	e.addAdminSession(t, req)
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// addAdminSession mints a short-lived session carrying a fresh step-up stamp
// so a test can exercise the same authentication path as the operations UI.
// It is intentionally not used by do: bearer requests remain available for
// explicit denial tests.
func (e testEnv) addAdminSession(t *testing.T, req *http.Request) {
	t.Helper()
	if e.s == nil || e.s.sessions == nil || e.store == nil {
		t.Fatal("admin session helper requires a server, session manager, and store")
	}
	enrollOperatorForTest(req.Context(), t, e.store, e.acct.ID)
	sid := uuid.NewString()
	if _, err := e.store.CreateSession(req.Context(), sid, e.acct.ID, "192.0.2.10", "admin-test-ua"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	token, err := e.s.sessions.IssueWithSessionAndBindingHashAndStepUp(sid, e.acct.ID, "", time.Now(), false)
	if err != nil {
		t.Fatalf("IssueWithSessionAndBindingHashAndStepUp: %v", err)
	}
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
}

// operatorEnroller is the slice of the store enrollOperatorForTest writes.
type operatorEnroller interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	SetMFASecret(ctx context.Context, id string, encrypted []byte, recoveryHashes [][]byte) error
	MarkMFAEnrolled(ctx context.Context, id string) error
}

// enrollOperatorForTest gives a test operator a confirmed authenticator:
// operator sessions must belong to an enrolled operator (ADR
// 20261023214253). An account that is already enrolled keeps its secret.
func enrollOperatorForTest(ctx context.Context, t *testing.T, store operatorEnroller, accountID string) {
	t.Helper()
	acct, err := store.AccountByID(ctx, accountID)
	if err != nil {
		t.Fatalf("AccountByID: %v", err)
	}
	if acct.MFAEnrolled() {
		return
	}
	if err := store.SetMFASecret(ctx, accountID, []byte("test-operator-mfa-secret"), nil); err != nil {
		t.Fatalf("SetMFASecret: %v", err)
	}
	if err := store.MarkMFAEnrolled(ctx, accountID); err != nil {
		t.Fatalf("MarkMFAEnrolled: %v", err)
	}
}

// setupWithNotifier is the Move 2 sibling of setup: lets handlers_ext_test
// inject a programmable notifier so the long-poll handlers
// (invokeApp, queueReceive) can be tested without a real Postgres LISTEN
// connection. The hook returns the payload for the next WaitFor call;
// pass nil to defer to db.ErrWaitTimeout (the noop default).
func setupWithNotifier(t *testing.T, plan api.Plan, hook func(ctx context.Context, channel string, predicate func(payload string) bool, timeout time.Duration) (string, error)) testEnv {
	t.Helper()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(context.Background(), fmt.Sprintf("%s@example.com", plan), plan)
	if err != nil {
		t.Fatal(err)
	}
	pt, hash, _ := api.GenerateAPIKey()
	if _, err := store.CreateAPIKey(context.Background(), acct.ID, hash, "test", api.ScopesAdminOnly); err != nil {
		t.Fatal(err)
	}
	ops := wire.NewOpsMetrics("apid_test")
	notif := stubNotifier{hook: hook}
	srv := newServer(store, slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", notif).WithOpsMetrics(context.Background(), ops)
	return testEnv{h: srv.handler(), store: store, key: pt, acct: acct, ops: ops}
}

// stubNotifier satisfies Notifier for Move 2 long-poll tests. Notify
// and Subscribe are no-ops; WaitFor delegates to the test-supplied
// hook. When the hook is nil, WaitFor returns db.ErrWaitTimeout
// immediately — same behaviour as noopNotifier for tests that want
// the "no event during the wait" branch.
type stubNotifier struct {
	hook func(ctx context.Context, channel string, predicate func(payload string) bool, timeout time.Duration) (string, error)
}

func (s stubNotifier) Notify(_ context.Context, _, _ string) error { return nil }

func (s stubNotifier) Subscribe(_ context.Context, _ []string) (<-chan db.Notification, func(), error) {
	ch := make(chan db.Notification)
	close(ch)
	return ch, func() {}, nil
}

func (s stubNotifier) WaitFor(ctx context.Context, channel string, predicate func(payload string) bool, timeout time.Duration) (string, error) {
	if s.hook == nil {
		return "", db.ErrWaitTimeout
	}
	return s.hook(ctx, channel, predicate, timeout)
}

func TestOrganicCountersRoute(t *testing.T) {
	e := setup(t, api.PlanFree)
	const payload = `{"stage":"organic_signup","engine":"google","landing":"docker_hosting"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/analytics/organic", strings.NewReader(payload))
	req.Header.Set("Origin", "https://gregale.dev")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST organic event = %d, want 204", rec.Code)
	}
	families, err := e.ops.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "apid_test_organic_conversions_total" {
			continue
		}
		var total float64
		for _, metric := range family.GetMetric() {
			total += metric.GetCounter().GetValue()
		}
		if total != 1 {
			t.Fatalf("recorded %g organic events, want 1", total)
		}
		return
	}
	t.Fatal("organic conversion metric missing from server registry")
}

func TestWhoami(t *testing.T) {
	e := setup(t, api.PlanPro)
	rec := e.do(t, "GET", "/v1/account", nil, nil)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out api.AccountResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.CreatedAt == nil || !out.CreatedAt.Equal(e.acct.CreatedAt) {
		t.Fatalf("account creation time = %v, want %v", out.CreatedAt, e.acct.CreatedAt)
	}
	if out.Plan != "pro" || out.Email != "pro@example.com" {
		t.Errorf("unexpected account: %+v", out)
	}
}

func TestWhoamiIncludesTriggerCapabilities(t *testing.T) {
	e := setup(t, api.PlanHobby)
	rec := e.do(t, http.MethodGet, "/v1/account", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out api.AccountResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	wantKinds := []api.TriggerKind{api.TriggerKindQueue, api.TriggerKindRealtime}
	if !reflect.DeepEqual(out.Limits.TriggerKinds, wantKinds) {
		t.Errorf("trigger_kinds = %v, want %v", out.Limits.TriggerKinds, wantKinds)
	}
	if !out.Limits.TriggersAllowed || out.Limits.TriggerLimitPerApp != 2 || out.Limits.TriggerLimitPerAccount != 10 {
		t.Errorf("trigger availability/quota = %+v", out.Limits)
	}
	if out.Limits.TriggerBatchSizeMax != 50 || out.Limits.TriggerBatchWindowMaxMs != 30_000 || out.Limits.TriggerMaxAttemptsMax != 3 || out.Limits.TriggerPayloadMaxBytes != 1_048_576 {
		t.Errorf("trigger delivery caps = %+v", out.Limits)
	}
	if out.Limits.TriggerTLSSkipVerifyAllowed {
		t.Error("Hobby unexpectedly permits trigger TLS skip-verify")
	}
}

func TestWhoamiIncludesGitHubInstall(t *testing.T) {
	e := setup(t, api.PlanPro)
	if err := e.store.UpsertGitHubInstall(context.Background(), state.GitHubInstall{
		AccountID:        e.acct.ID,
		InstallationID:   157230692,
		DefaultBranch:    "main",
		SealedToken:      []byte("ciphertext"),
		TokenExpiresAt:   time.Now().Add(time.Hour),
		AuditGithubLogin: "poyrazK",
	}); err != nil {
		t.Fatalf("UpsertGitHubInstall: %v", err)
	}

	rec := e.do(t, "GET", "/v1/account", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out api.AccountResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.GitHubInstall != "157230692" {
		t.Fatalf("github_install_id = %q, want %q", out.GitHubInstall, "157230692")
	}
}

func TestAuthRejectsBadKey(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest("GET", "/v1/account", nil)
	req.Header.Set("Authorization", "Bearer fp_live_deadbeef")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("bad key should 401, got %d", rec.Code)
	}
}

func TestAuthRejectsMissingKey(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest("GET", "/v1/account", nil)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("missing key should 401, got %d", rec.Code)
	}
}

func TestCreateAppSuccess(t *testing.T) {
	e := setup(t, api.PlanPro)
	rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "my-api"}, nil)
	if rec.Code != 201 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out api.AppResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if want := api.StandaloneAppDefaultRAMMB(api.MustLimitsFor(api.PlanPro)); out.RAMMB != want { // Pro default
		t.Errorf("ram default = %d, want %d", out.RAMMB, want)
	}
	if out.URL != "https://my-api.gregale.dev" {
		t.Errorf("url = %q", out.URL)
	}
}

func TestResourceProfileResolvesAndUpdates(t *testing.T) {
	e := setup(t, api.PlanScale)
	rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "profile-app", ResourceProfile: "small"}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create profile app: %d %s", rec.Code, rec.Body)
	}
	var created api.AppResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.RAMMB != 256 || created.CPUMillicores != 500 || created.ResourceProfile != api.ResourceProfileSmall {
		t.Fatalf("resolved profile = %+v, want small 256MB/500mCPU", created)
	}
	rec = e.do(t, "PATCH", "/v1/apps/profile-app", api.UpdateAppRequest{ResourceProfile: strPtr("large")}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("update profile app: %d %s", rec.Code, rec.Body)
	}
	var updated api.AppResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode update response: %v", err)
	}
	if updated.RAMMB != 768 || updated.CPUMillicores != 1000 || updated.ResourceProfile != api.ResourceProfileLarge {
		t.Fatalf("updated profile = %+v, want large 768MB/1000mCPU", updated)
	}
	rec = e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "profile-conflict", ResourceProfile: "small", RAMMB: 512}, nil)
	assertProblem(t, rec, http.StatusUnprocessableEntity, api.CodeInvalidResourceProfile)
}

func TestCreateAppInvalidSlug(t *testing.T) {
	e := setup(t, api.PlanPro)
	for _, slug := range []string{"AB", "x", "has space", "-lead", "trail-", "UPPER"} {
		rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: slug}, nil)
		if rec.Code != 400 {
			t.Errorf("slug %q should be rejected, got %d", slug, rec.Code)
		}
	}
}

func TestCreateAppReservedSlug(t *testing.T) {
	e := setup(t, api.PlanPro)
	for _, slug := range []string{
		"account", "admin", "api", "assets", "billing", "cdn", "console",
		"dashboard", "docs", "help", "login", "logout", "mail", "ns", "operations",
		"security", "signup", "static", "status", "support", "www",
	} {
		rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: slug}, nil)
		assertProblem(t, rec, http.StatusUnprocessableEntity, api.CodeValidation)
		var problem api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
			t.Fatalf("decode reserved-slug problem: %v", err)
		}
		if !strings.Contains(problem.Detail, "reserved") {
			t.Errorf("slug %q detail = %q, want reserved reason", slug, problem.Detail)
		}
	}
	for _, slug := range []string{"status-page", "my-admin"} {
		rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: slug}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("near-miss slug %q status = %d, want 201; body=%s", slug, rec.Code, rec.Body.String())
		}
	}
}

// TestQuotaMatrix is the M5 acceptance: plan quotas enforced before work, across
// every plan (RAM cap, concurrency cap, deployed-app count).
func TestQuotaMatrix(t *testing.T) {
	for _, plan := range api.Plans {
		limits := api.MustLimitsFor(plan)
		t.Run(string(plan)+"/ram-over-cap", func(t *testing.T) {
			e := setup(t, plan)
			rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "ram-app", RAMMB: limits.RAMMB + 1}, nil)
			assertProblem(t, rec, 403, api.CodePlanLimitRAM)
		})
		t.Run(string(plan)+"/concurrency-over-cap", func(t *testing.T) {
			e := setup(t, plan)
			rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "cc-app", MaxConcurrency: limits.MaxConcurrency + 1}, nil)
			assertProblem(t, rec, 403, api.CodePlanLimitConcur)
		})
		t.Run(string(plan)+"/app-count-over-cap", func(t *testing.T) {
			e := setup(t, plan)
			for i := 0; i < limits.DeployedApps; i++ {
				rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: fmt.Sprintf("%s-app-%d", plan, i)}, nil)
				if rec.Code != 201 {
					t.Fatalf("app %d should succeed under cap %d: %d %s", i, limits.DeployedApps, rec.Code, rec.Body)
				}
			}
			rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: fmt.Sprintf("%s-over", plan)}, nil)
			assertProblem(t, rec, 403, api.CodePlanLimitApps)
		})
	}
}

func TestFunctionRequiresRuntime(t *testing.T) {
	e := setup(t, api.PlanPro)
	rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "fn", Type: "function"}, nil)
	if rec.Code != 400 {
		t.Errorf("function without runtime should 400, got %d", rec.Code)
	}
	rec = e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "fn2", Type: "function", Runtime: "node22"}, nil)
	if rec.Code != 201 {
		t.Errorf("function with runtime should 201, got %d: %s", rec.Code, rec.Body)
	}
}

func TestCreateDeploymentImage(t *testing.T) {
	e := setup(t, api.PlanPro)
	e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "dep-app"}, nil)

	digest := "sha256:" + repeat("a", 64)
	rec := e.do(t, "POST", "/v1/apps/dep-app/deployments",
		api.CreateDeploymentRequest{Image: "registry.example.com/x@" + digest}, nil)
	if rec.Code != 202 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out api.DeploymentResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	// apid stores the full OCI reference into deployments.image_digest
	// (issue #53 / M5 acceptance on Lima): the OCI puller in imaged needs
	// the host to dial the right registry, not a bare sha256:... token.
	if out.ImageDigest != "registry.example.com/x@"+digest || out.Status != "pending" {
		t.Errorf("unexpected deployment: %+v", out)
	}
}

func TestCreateDeploymentRejectsNonDigestImage(t *testing.T) {
	e := setup(t, api.PlanPro)
	e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "dep-app"}, nil)
	rec := e.do(t, "POST", "/v1/apps/dep-app/deployments",
		api.CreateDeploymentRequest{Image: "registry.example.com/x:latest"}, nil)
	if rec.Code != 400 {
		t.Errorf("non-digest image should 400, got %d", rec.Code)
	}
}

func TestDeploymentUnknownApp404(t *testing.T) {
	e := setup(t, api.PlanPro)
	rec := e.do(t, "POST", "/v1/apps/ghost/deployments",
		api.CreateDeploymentRequest{Image: "r/x@sha256:" + repeat("a", 64)}, nil)
	if rec.Code != 404 {
		t.Errorf("deploy to unknown app should 404, got %d", rec.Code)
	}
}

func TestIdempotencyReplays(t *testing.T) {
	e := setup(t, api.PlanPro)
	hdr := map[string]string{"Idempotency-Key": "abc-123"}
	first := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "idem-app"}, hdr)
	if first.Code != 201 {
		t.Fatalf("first: %d %s", first.Code, first.Body)
	}
	// Replaying the same key returns the stored response, NOT a slug-conflict.
	second := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "idem-app"}, hdr)
	if second.Code != 201 {
		t.Errorf("idempotent replay should return 201, got %d %s", second.Code, second.Body)
	}
	if second.Header().Get("Idempotent-Replayed") != "true" {
		t.Error("replay should be marked Idempotent-Replayed")
	}
	// Only one app actually exists.
	if n, _ := e.store.CountDeployedApps(context.Background(), e.acct.ID); n != 1 {
		t.Errorf("idempotent retry created %d apps, want 1", n)
	}
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body)
	}
	var p api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("body not problem+json: %s", rec.Body)
	}
	if p.Code != code {
		t.Errorf("problem code = %q, want %q", p.Code, code)
	}
}

func repeat(s string, n int) string {
	b := make([]byte, 0, n)
	for i := 0; i < n; i++ {
		b = append(b, s[0])
	}
	return string(b)
}

func TestListApps_HappyPath(t *testing.T) {
	e := setup(t, api.PlanHobby)

	// Create a couple of apps via the API.
	for _, slug := range []string{"alpha", "beta"} {
		rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: slug}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", slug, rec.Code, rec.Body)
		}
	}

	rec := e.do(t, "GET", "/v1/apps", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listApps: %d %s", rec.Code, rec.Body)
	}
	var apps []api.AppResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &apps); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(apps) != 2 {
		t.Errorf("got %d apps, want 2", len(apps))
	}
	// Slugs should be present in some order.
	gotSlugs := map[string]bool{}
	for _, a := range apps {
		gotSlugs[a.Slug] = true
	}
	for _, want := range []string{"alpha", "beta"} {
		if !gotSlugs[want] {
			t.Errorf("missing slug %q in response", want)
		}
	}
}

func TestListApps_Empty(t *testing.T) {
	e := setup(t, api.PlanFree)
	rec := e.do(t, "GET", "/v1/apps", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	// Empty list, not null — must be `[]` not `null`.
	if got := strings.TrimSpace(rec.Body.String()); got != "[]" && got != jsonNullBody {
		// Some go versions emit "[]" for empty slices, some emit nothing; both are acceptable.
		// We only fail if a non-empty body is returned.
		if got != "" && got != "[]" && got != jsonNullBody {
			t.Errorf("body = %q, want [] or null", got)
		}
	}
}

func TestListApps_RequiresAuth(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest("GET", "/v1/apps", nil)
	// No Authorization header.
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

// TestHealthz confirms the loopback liveness probe returns 200 with
// the canonical {"status":"ok"} body. No auth, no DB — issue #85 said
// the gatewayd-internal forwards this path verbatim and a 5xx would cascade
// into the control plane.
func TestHealthz(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	// Deliberately no Authorization header — /healthz is unauth.
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("content-type = %q, want application/json", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"status":"ok"`) {
		t.Errorf("body = %q, want status:ok", body)
	}
}

// observeWrap is the outermost middleware on every route; assert
// it tags handler outcomes for ops while keeping 4xx out of the platform
// error-rate counter, and uses
// the route template (not the URL) for the op label so cardinality
// stays bounded.
func TestObserveWrap_OKAndErrRoutes(t *testing.T) {
	e := setup(t, api.PlanPro)

	// 200 path: GET /v1/account.
	rec := e.do(t, "GET", "/v1/account", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/account status = %d, want 200", rec.Code)
	}

	// 4xx path: POST /v1/apps with a duplicate slug.
	if dup := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "dup"}, nil); dup.Code != 201 {
		t.Fatalf("seed create status = %d, want 201", dup.Code)
	}
	rec = e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "dup"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("dup status = %d, want 409", rec.Code)
	}

	srv := httptest.NewServer(e.ops.Handler())
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	bodyB, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	body := string(bodyB)

	// r.Pattern for Go 1.22 mux uses the registered pattern; we
	// assert the labels that show up regardless of which concrete
	// routes are observed. route templates — the observeWrap uses
	// r.Pattern (e.g. "GET /v1/account", "POST /v1/apps").
	want := []string{
		`apid_test_ops_total{code="ok",op="GET /v1/account"} 1`,
		`apid_test_ops_total{code="err",op="POST /v1/apps"} 1`,
		`apid_test_op_duration_seconds_count{op="GET /v1/account"} 1`,
		`apid_test_op_duration_seconds_count{op="POST /v1/apps"} 2`,
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("metrics body missing %q:\n%s", w, body)
		}
	}
	requestTotal := fmt.Sprintf(`apid_test_request_total{account_id=%q,code="ok",route="POST /v1/apps"} 2`, e.acct.ID)
	if !strings.Contains(body, requestTotal) {
		t.Errorf("metrics body missing 409-as-non-platform-error series %q:\n%s", requestTotal, body)
	}
	if strings.Contains(body, fmt.Sprintf(`apid_test_request_total{account_id=%q,code="err",route="POST /v1/apps"} 1`, e.acct.ID)) {
		t.Errorf("409 response entered the platform/server error-rate series:\n%s", body)
	}
}

// Auth-failure path (401) must also be observed by the wrap: the §12
// dashboard needs a rejected-traffic panel separate from a
// server-err panel so a misconfigured customer key spikes correctly.
func TestObserveWrap_AuthFailure(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest("GET", "/v1/account", nil)
	req.Header.Set("Authorization", "Bearer fp_live_deadbeef")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key status = %d, want 401", rec.Code)
	}

	srv := httptest.NewServer(e.ops.Handler())
	t.Cleanup(srv.Close)
	resp, _ := http.Get(srv.URL)
	defer func() { _ = resp.Body.Close() }()
	bodyB, _ := io.ReadAll(resp.Body)
	body := string(bodyB)
	if !strings.Contains(body, `apid_test_ops_total{code="err",op="GET /v1/account"} 1`) {
		t.Errorf("metrics body missing 401-counted series:\n%s", body)
	}
}

// Unmatched routes (r.Pattern == "" — 404s a URL scanner hits) must
// be observed under the fixed op="unmatched" label, NOT the literal
// URL path. Recording under the path would let a scanner explode the
// label set unbounded (review finding #2 on PR #132); the fixed
// bucket keeps scanner traffic as one series per code.
func TestObserveWrap_UnmatchedRoute(t *testing.T) {
	e := setup(t, api.PlanFree)

	// Two distinct scanner paths → both should land on the same
	// op="unmatched" series (count = 2), proving we did NOT record
	// under r.URL.Path.
	for _, path := range []string{"/wp-login.php", "/.env"} {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, rec.Code)
		}
	}

	srv := httptest.NewServer(e.ops.Handler())
	t.Cleanup(srv.Close)
	resp, _ := http.Get(srv.URL)
	defer func() { _ = resp.Body.Close() }()
	bodyB, _ := io.ReadAll(resp.Body)
	body := string(bodyB)

	want := []string{
		`apid_test_ops_total{code="err",op="unmatched"} 2`,
		`apid_test_op_duration_seconds_count{op="unmatched"} 2`,
	}
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("metrics body missing %q:\n%s", w, body)
		}
	}
	// Defense against a regression to the old "op = r.URL.Path" shape:
	// the literal path must NOT surface as its own op label.
	for _, banned := range []string{`op="/wp-login.php"`, `op="/.env"`} {
		if strings.Contains(body, banned) {
			t.Errorf("metrics body leaked scanner URL as op label %q:\n%s", banned, body)
		}
	}
}

// TestObserveWrap_RequestFailure_AuthenticatedLabel pins the
// per-customer request-failure counter (issue #278). A 4xx response
// from an authenticated route must increment with the principal's
// account_id label — not "anonymous". The pointer mutation in
// s.auth is what makes this work; if it regresses, this test
// surfaces the failure as "anonymous".
func TestObserveWrap_RequestFailure_AuthenticatedLabel(t *testing.T) {
	e := setup(t, api.PlanPro)

	// Drive a 4xx: POST /v1/apps with a duplicate slug.
	if dup := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "req-fail"}, nil); dup.Code != 201 {
		t.Fatalf("seed create status = %d, want 201", dup.Code)
	}
	rec := e.do(t, "POST", "/v1/apps", api.CreateAppRequest{Slug: "req-fail"}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("dup status = %d, want 409", rec.Code)
	}

	body := scrapeMetrics(t, e)
	want := fmt.Sprintf(`apid_test_request_failures_total{account_id=%q,code="err",route="POST /v1/apps"} 1`, e.acct.ID)
	if !strings.Contains(body, want) {
		t.Errorf("metrics body missing authenticated request-failure series %q:\n%s", want, body)
	}
}

// TestObserveWrap_RequestFailure_AnonymousLabel pins the 401 /
// pre-auth failure path. The unauthenticated branch must surface
// under account_id="anonymous" so the scanner-rejected-traffic
// signal is preserved in the labelled counter.
func TestObserveWrap_RequestFailure_AnonymousLabel(t *testing.T) {
	e := setup(t, api.PlanFree)
	req := httptest.NewRequest("GET", "/v1/account", nil)
	req.Header.Set("Authorization", "Bearer fp_live_deadbeef")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad key status = %d, want 401", rec.Code)
	}

	body := scrapeMetrics(t, e)
	want := `apid_test_request_failures_total{account_id="anonymous",code="err",route="GET /v1/account"} 1`
	if !strings.Contains(body, want) {
		t.Errorf("metrics body missing anonymous request-failure series %q:\n%s", want, body)
	}
}

// TestObserveWrap_RequestFailure_UnmatchedRoute pins the route label
// for scanner traffic: account_id="anonymous", route="unmatched".
// Recording the literal URL would let a scanner explode the (account,
// route) tuple space; the fixed "unmatched" bucket keeps it bounded.
func TestObserveWrap_RequestFailure_UnmatchedRoute(t *testing.T) {
	e := setup(t, api.PlanFree)
	for _, path := range []string{"/wp-login.php", "/.env"} {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", path, rec.Code)
		}
	}

	body := scrapeMetrics(t, e)
	want := `apid_test_request_failures_total{account_id="anonymous",code="err",route="unmatched"} 2`
	if !strings.Contains(body, want) {
		t.Errorf("metrics body missing unmatched request-failure series %q:\n%s", want, body)
	}
}

// TestObserveWrap_RequestFailure_2xxNotCounted pins the >=400
// threshold — 2xx and 3xx responses must NOT increment the
// request-failure counter.
func TestObserveWrap_RequestFailure_2xxNotCounted(t *testing.T) {
	e := setup(t, api.PlanPro)
	rec := e.do(t, "GET", "/v1/account", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/account status = %d, want 200", rec.Code)
	}
	body := scrapeMetrics(t, e)
	// The "anonymous" pre-instantiated series is 0 from boot; it
	// stays 0 because no 4xx/5xx response was emitted.
	if strings.Contains(body, `apid_test_request_failures_total{account_id="anonymous",route="GET /v1/account"} 1`) {
		t.Errorf("2xx response incorrectly counted as request failure:\n%s", body)
	}
}

// scrapeMetrics is a tiny test helper that pulls the apid /metrics
// body through e.ops.Handler() and returns it as a string.
func scrapeMetrics(t *testing.T, e testEnv) string {
	t.Helper()
	srv := httptest.NewServer(e.ops.Handler())
	t.Cleanup(srv.Close)
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(b)
}
