// Whitebox tests for handleSourceRefDeploy (cmd/apid/handlers_source_ref.go,
// DEPLOY-PROV-4 / ADR-092, issue #739). Pins the wire contract +
// audit shape + IDOR posture + idempotency replay + cap + transport-error
// mapping for the new route.
//
// The githubd side is mocked via a recording GithubdClient so the
// handler tests can exercise the round-trip without a real socket.
// The recording fake exposes a one-shot canned response for the
// StreamSourceRef RPC; token minting is owned by githubd.
// and records the (account_id, installation_id, repo, ref, max_bytes)
// tuple so the audit + spool pipelines can assert on it after the
// handler returns.
//
// Coverage:
//
//   - IDOR (other-account slug)             → 404
//   - missing repo / ref                    → 400 validation
//   - malformed ref shape                   → 400 code=invalid_ref
//   - missing durable install               → 404 code=github_install_not_found
//   - happy path JSON deploy                → 202 + deployment row + kind=github
//   - transport error on stream             → 503 code=source_ref_unavailable
//   - cap trip mid-stream                   → 413 code=source_too_large
//   - unsupported format                    → 400 validation
//   - idempotency replay                    → 202 + Idempotent-Replayed: true
//   - raw install token NEVER on wire       → pinned in TestSourceRef_HappyPath
package apidserver

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// sourceRefFake is the recording GithubdClient used by every test
// in this file. It records the most recent (mint, stream) call so
// the test can assert on the (account_id, installation_id, repo,
// ref, max_bytes) tuple after the handler returns.
//
// The handler reads the install row from state.Store (via
// resolveInstallToken), so the fake must be paired with a
// state.GitHubInstall row on the mem store. The helper
// newSourceRefTestServer wires both sides.
type sourceRefFake struct {
	mux sync.Mutex

	// Recorded calls.
	mintCalls  int
	mintAcctID string
	mintInstID int64

	streamCalls    int
	streamAcctID   string
	streamInstID   int64
	streamRepo     string
	streamRef      string
	streamMaxBytes int64
	// streamDeadline is the deadline the fetch ran under (zero: none).
	streamDeadline time.Time
	branchRepo     string
	branchName     string
	branchCalls    int

	// Programmable responses.
	mintToken     string
	mintExpiresAt time.Time
	mintErr       error

	streamBody       io.ReadCloser // closed by caller; bytes flow to validateAndSpool
	streamTruncate   bool
	streamBytes      int64
	streamSHA        string
	streamStatsErr   error
	streamErr        error
	branchSHA        string
	branchFound      bool
	branchErr        error
	reposByInstall   map[int64][]Repo
	repoErrByInstall map[int64]error
	listRepoCalls    []int64
}

func (f *sourceRefFake) MintInstallationToken(_ context.Context, acctID string, instID int64) (string, time.Time, error) {
	f.mux.Lock()
	defer f.mux.Unlock()
	f.mintCalls++
	f.mintAcctID = acctID
	f.mintInstID = instID
	if f.mintErr != nil {
		return "", time.Time{}, f.mintErr
	}
	return f.mintToken, f.mintExpiresAt, nil
}

func (f *sourceRefFake) StreamSourceRef(ctx context.Context, acctID string, instID int64, repo, ref string, maxBytes int64) (*StreamSourceRefResult, error) {
	f.mux.Lock()
	defer f.mux.Unlock()
	f.streamCalls++
	f.streamDeadline, _ = ctx.Deadline()
	f.streamAcctID = acctID
	f.streamInstID = instID
	f.streamRepo = repo
	f.streamRef = ref
	f.streamMaxBytes = maxBytes
	if f.streamErr != nil {
		return nil, f.streamErr
	}
	return &StreamSourceRefResult{
		Body: f.streamBody,
		Stats: &StreamSourceRefStats{
			Truncated:         f.streamTruncate,
			BytesStreamed:     f.streamBytes,
			ResolvedCommitSHA: f.streamSHA,
			Err:               f.streamStatsErr,
		},
	}, nil
}

func (f *sourceRefFake) GetBranchHead(_ context.Context, _ string, _ int64, repo, branch string) (string, bool, error) {
	f.mux.Lock()
	defer f.mux.Unlock()
	f.branchRepo = repo
	f.branchName = branch
	f.branchCalls++
	return f.branchSHA, f.branchFound, f.branchErr
}

// Stub-out the rest of the GithubdClient surface — handleSourceRefDeploy
// doesn't touch these, but the interface contract requires them.
func (f *sourceRefFake) VerifyInstallation(context.Context, int64, string) (bool, string, string, error) {
	return false, "", "", nil
}
func (f *sourceRefFake) GetInstallState(context.Context, string) (InstallState, string, string, error) {
	return InstallStateBound, "", "", nil
}
func (f *sourceRefFake) ExchangeOAuthCode(context.Context, string, string, string) (string, string, error) {
	return "", "", nil
}
func (f *sourceRefFake) ListInstallableRepos(_ context.Context, _ string, installationID int64) ([]Repo, error) {
	f.mux.Lock()
	defer f.mux.Unlock()
	f.listRepoCalls = append(f.listRepoCalls, installationID)
	if err := f.repoErrByInstall[installationID]; err != nil {
		return nil, err
	}
	return f.reposByInstall[installationID], nil
}
func (f *sourceRefFake) BindAppRepo(context.Context, string, string, int64, string, string) (string, error) {
	return "", nil
}
func (f *sourceRefFake) UnbindAppRepo(context.Context, string, string) error { return nil }
func (f *sourceRefFake) GetAppBinding(context.Context, string, string) (AppBinding, error) {
	return AppBinding{}, nil
}
func (f *sourceRefFake) CreateDeploymentFromPush(context.Context, string, string, string, string) (string, string, error) {
	return "", "", nil
}
func (f *sourceRefFake) WriteCheck(context.Context, string, string, CheckPhase, string, string) error {
	return nil
}
func (f *sourceRefFake) Close() error { return nil }

// nopReadCloser wraps a *bytes.Reader as an io.ReadCloser for the
// streaming fake.
type nopReadCloser struct{ *bytes.Reader }

func (nopReadCloser) Close() error { return nil }

type sourceRefFailingReader struct {
	data []byte
	done bool
}

func (r *sourceRefFailingReader) Read(p []byte) (int, error) {
	if r.done {
		return 0, errors.New("simulated mid-stream failure")
	}
	r.done = true
	return copy(p, r.data), nil
}

func (*sourceRefFailingReader) Close() error { return nil }

// buildSourceRefTarGz returns a minimal valid tar.gz with one
// `index.js` file. Used to feed the streaming fake so
// validateAndSpool has something to validate.
func buildSourceRefTarGz(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "exports.handler = () => 1;\n"
	hdr := &tar.Header{Name: "index.js", Mode: 0644, Size: int64(len(body))}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar header: %v", err)
	}
	if _, err := tw.Write([]byte(body)); err != nil {
		t.Fatalf("tar write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func buildSourceRefTarGzWithManifest(t *testing.T, manifest string) []byte {
	t.Helper()
	return buildSourceRefTarGzWithEntries(t, map[string]string{
		"gregale-source-main/index.js":     "exports.handler = () => 1;\n",
		"gregale-source-main/gregale.yaml": manifest,
	})
}

func buildSourceRefTarGzWithEntries(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range entries {
		hdr := &tar.Header{Name: name, Mode: 0644, Size: int64(len(body))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar header: %v", err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

// sourceRefTestEnv bundles the wiring every test in this file uses:
// the http.Handler, the programmed fake, the store, the API key,
// and a pre-baked 1-file tar.gz for the success path.
//
// Wire-up: builds a memstore, seeds an account + app + durable
// install row at installID, generates an admin-scope API key, and
// constructs the apid handler with the programmable GithubdClient
// from newServerWithDeps. Mirrors the shape of newOAuthTestServer
// (handlers_oauth_test.go) and newBindPickerTestServer
// (handlers_install_github_test.go).
type sourceRefTestEnv struct {
	h       http.Handler
	srv     *server
	store   *state.MemStore
	gh      *sourceRefFake
	key     string
	acctID  string
	appID   string
	tarball []byte
}

func newSourceRefTestServer(t *testing.T, plan api.Plan, slug string, installID int64) sourceRefTestEnv {
	t.Helper()
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())
	t.Setenv("FAAS_SCAN_SPOOL_ROOT", t.TempDir())

	store := state.NewMemStore()
	gh := &sourceRefFake{
		mintToken:     "gh_tok_test",
		mintExpiresAt: time.Now().Add(time.Hour),
		reposByInstall: map[int64][]Repo{
			installID: {{FullName: "onebox-faas/hello", DefaultBranch: "main"}},
		},
	}
	acct, err := store.CreateAccount(context.Background(), "src-ref@example.com", plan)
	if err != nil {
		t.Fatalf("seed account: %v", err)
	}
	pt, hash, err := api.GenerateAPIKey()
	if err != nil {
		t.Fatalf("generate api key: %v", err)
	}
	if _, err := store.CreateAPIKey(context.Background(), acct.ID, hash, "test", api.ScopesAdminOnly); err != nil {
		t.Fatalf("seed api key: %v", err)
	}
	app, err := store.CreateApp(context.Background(), state.App{
		AccountID: acct.ID,
		Slug:      slug,
		Status:    state.AppActive,
	})
	if err != nil {
		t.Fatalf("seed app: %v", err)
	}
	if err := store.UpsertGitHubInstall(context.Background(), state.GitHubInstall{
		AccountID:        acct.ID,
		InstallationID:   installID,
		AuditGithubLogin: "alice",
	}); err != nil {
		t.Fatalf("seed install: %v", err)
	}

	srv := newServerWithDeps(store,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		"gregale.dev",
		noopNotifier{},
		"", noopMailer{}, gh, nil, nil,
		15*60_000_000_000, "",
	)
	return sourceRefTestEnv{
		h:       srv.handler(),
		srv:     srv,
		store:   store,
		gh:      gh,
		key:     pt,
		acctID:  acct.ID,
		appID:   app.ID,
		tarball: buildSourceRefTarGz(t),
	}
}

// post issues a POST with the bearer key + JSON body.
func (e sourceRefTestEnv) post(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	return e.postWithHeaders(t, path, body, nil)
}

// postWithIdempotency issues a POST with the bearer key, JSON
// body, and an Idempotency-Key header. Used by the idempotency
// replay test to stamp a stable key the second POST can repeat.
func (e sourceRefTestEnv) postWithIdempotency(t *testing.T, path string, body any, key string) *httptest.ResponseRecorder {
	t.Helper()
	return e.postWithHeaders(t, path, body, map[string]string{"Idempotency-Key": key})
}

// postWithHeaders is the canonical POST helper; post +
// postWithIdempotency are thin wrappers around it.
func (e sourceRefTestEnv) postWithHeaders(t *testing.T, path string, body any, hdrs map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest("POST", path, r)
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// bodyCode extracts the RFC 7807 Code from a wire response. Returns
// the empty string when the body is not a Problem envelope.
func bodyCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var p api.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		return ""
	}
	return p.Code
}

// ----------------------------------------------------------------------------
// Tests follow.
// ----------------------------------------------------------------------------

// TestSourceRef_IDOR pins the cross-account slug guard.
func TestSourceRef_IDOR(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "victim", 9999)

	// Caller's API key is for e.acctID. Target a slug owned by
	// a DIFFERENT account. The store the test creates doesn't
	// share rows with e.store, so even though the slug exists
	// in the other store, e.store.AppBySlug returns ErrNotFound
	// (which loadAppAndPreflight maps to 404).
	other := state.NewMemStore()
	otherAcct, _ := other.CreateAccount(context.Background(), "other@example.com", api.PlanPro)
	other.CreateApp(context.Background(), state.App{
		AccountID: otherAcct.ID, Slug: "evil", Status: state.AppActive,
	})

	rec := e.post(t, "/v1/apps/evil/deployments/source-ref",
		api.SourceRefDeployRequest{Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567"})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
}

// TestSourceRef_BadRef covers the cheap pre-flight ref-shape guard.
func TestSourceRef_BadRef(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 9999)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	cases := []struct {
		name string
		ref  string
		code string
	}{
		{"empty", "", ""}, // missing field → plain 400 validation, not CodeInvalidRef
		{"too short", "abc", api.CodeInvalidRef},
		{"path traversal", "main/../../etc", api.CodeInvalidRef},
		{"shell injection", "main;rm -rf /", api.CodeInvalidRef},
		{"spaces", "feature branch", api.CodeInvalidRef},
		{"wildcard", "feature*", api.CodeInvalidRef},
		{"trailing dot", "release.", api.CodeInvalidRef},
		{"at sign", "@", api.CodeInvalidRef},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := e.post(t, "/v1/apps/x/deployments/source-ref",
				api.SourceRefDeployRequest{Repo: "onebox-faas/hello", Ref: tc.ref})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 for %q", rec.Code, tc.ref)
			}
			if tc.code == "" {
				return
			}
			if got := bodyCode(t, rec); got != tc.code {
				t.Errorf("code = %q, want %q", got, tc.code)
			}
		})
	}
}

// TestSourceRef_NoInstall pins the 404 code=github_install_not_found
// contract for customers who haven't bound a GitHub App yet.
func TestSourceRef_NoInstall(t *testing.T) {
	t.Setenv("FAAS_SPOOL_ROOT", t.TempDir())

	store := state.NewMemStore()
	gh := &sourceRefFake{} // resolvesInstallToken never reaches mint when install row missing
	acct, _ := store.CreateAccount(context.Background(), "src@example.com", api.PlanPro)
	pt, hash, _ := api.GenerateAPIKey()
	if _, err := store.CreateAPIKey(context.Background(), acct.ID, hash, "test", api.ScopesAdminOnly); err != nil {
		t.Fatalf("seed apikey: %v", err)
	}
	store.CreateApp(context.Background(), state.App{
		AccountID: acct.ID, Slug: "x", Status: state.AppActive,
	})

	srv := newServerWithDeps(store,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		"gregale.dev", noopNotifier{}, "", noopMailer{}, gh, nil, nil,
		15*60_000_000_000, "")
	env := sourceRefTestEnv{h: srv.handler(), store: store, gh: gh, key: pt, acctID: acct.ID}

	rec := env.post(t, "/v1/apps/x/deployments/source-ref",
		api.SourceRefDeployRequest{
			Repo: "onebox-faas/hello",
			Ref:  "0123456789abcdef0123456789abcdef01234567",
		})

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body)
	}
	if got := bodyCode(t, rec); got != api.CodeGitHubInstallNotFound {
		t.Errorf("code = %q, want %q", got, api.CodeGitHubInstallNotFound)
	}
}

func TestSourceRef_UnboundRepoResolvesOlderMatchingInstallation(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 101)
	if err := e.store.UpsertGitHubInstall(context.Background(), state.GitHubInstall{
		AccountID: e.acctID, InstallationID: 202, AuditGithubLogin: "newer-install",
		SealedAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed second install: %v", err)
	}
	e.gh.reposByInstall[202] = []Repo{{FullName: "other-org/service"}}
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello",
		Ref:  "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.streamInstID != 101 {
		t.Fatalf("stream installation = %d, want older matching installation 101", e.gh.streamInstID)
	}
	if got := e.gh.listRepoCalls; len(got) != 2 || got[0] != 101 || got[1] != 202 {
		t.Fatalf("repository lookup order = %v, want [101 202]", got)
	}
}

func TestSourceRef_ExactBindingSkipsRepositoryCatalogResolution(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 101)
	if err := e.store.UpsertGitHubInstall(context.Background(), state.GitHubInstall{
		AccountID: e.acctID, InstallationID: 202, AuditGithubLogin: "newer-install",
	}); err != nil {
		t.Fatalf("seed second install: %v", err)
	}
	if err := e.store.UpsertGithubInstallBinding(context.Background(), state.GitHubBinding{
		AppID: e.appID, AccountID: e.acctID, BindingID: "source-ref-binding",
		InstallID: 101, RepoFullName: "OneBox-FaaS/Hello", ProductionBranch: "main",
	}); err != nil {
		t.Fatalf("seed exact binding: %v", err)
	}
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello",
		Ref:  "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.streamInstID != 101 || len(e.gh.listRepoCalls) != 0 {
		t.Fatalf("exact binding used install=%d catalog calls=%v, want 101 and no catalog calls",
			e.gh.streamInstID, e.gh.listRepoCalls)
	}
}

func TestSourceRef_UnboundRepoRejectsZeroAndMultipleInstallMatches(t *testing.T) {
	const sha40 = "0123456789abcdef0123456789abcdef01234567"
	t.Run("not accessible", func(t *testing.T) {
		e := newSourceRefTestServer(t, api.PlanPro, "x", 101)
		e.gh.reposByInstall[101] = nil
		rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
			Repo: "onebox-faas/hello", Ref: sha40,
		})
		if rec.Code != http.StatusForbidden || bodyCode(t, rec) != api.CodeGitHubRepoNotAccessible {
			t.Fatalf("status/code = %d/%q, want 403/%q; body=%s",
				rec.Code, bodyCode(t, rec), api.CodeGitHubRepoNotAccessible, rec.Body)
		}
	})
	t.Run("ambiguous", func(t *testing.T) {
		e := newSourceRefTestServer(t, api.PlanPro, "x", 101)
		if err := e.store.UpsertGitHubInstall(context.Background(), state.GitHubInstall{
			AccountID: e.acctID, InstallationID: 202, AuditGithubLogin: "second",
		}); err != nil {
			t.Fatalf("seed second install: %v", err)
		}
		e.gh.reposByInstall[202] = []Repo{{FullName: "ONEBOX-FAAS/HELLO"}}
		rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
			Repo: "onebox-faas/hello", Ref: sha40,
		})
		if rec.Code != http.StatusConflict || bodyCode(t, rec) != api.CodeGitHubInstallAmbiguous {
			t.Fatalf("status/code = %d/%q, want 409/%q; body=%s",
				rec.Code, bodyCode(t, rec), api.CodeGitHubInstallAmbiguous, rec.Body)
		}
	})
}

// TestSourceRef_HappyPath is the central coverage pin: a JSON POST
// with a valid 40-char ref reaches the githubd gRPC bridge once
// (the bridge owns token minting + archive streaming), the spool
// pipeline writes the tarball, the
// deployment row carries Kind=DeploymentKindGitHub + CommitSHA +
// SourceURL="github://<repo>@<sha>", the audit row carries
// {repo, ref, source_sha, install_id, app_id, deployment_id, build_id}
// (and NEVER the raw install token), and the raw install token is
// NEVER in the wire response.
func TestSourceRef_HappyPath(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	const sha40 = "0123456789abcdef0123456789abcdef01234567"
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello",
		Ref:  sha40,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.mintCalls != 0 {
		t.Errorf("mintCalls = %d, want 0 (githubd owns token minting)", e.gh.mintCalls)
	}
	if e.gh.streamCalls != 1 {
		t.Errorf("streamCalls = %d, want 1", e.gh.streamCalls)
	}
	if e.gh.streamRepo != "onebox-faas/hello" || e.gh.streamRef != sha40 {
		t.Errorf("stream(repo=%q ref=%q), want repo=onebox-faas/hello ref=%s",
			e.gh.streamRepo, e.gh.streamRef, sha40)
	}
	if got, want := e.gh.streamMaxBytes, int64(250)*1024*1024; got != want {
		t.Errorf("max_bytes = %d, want %d (Pro source cap)", got, want)
	}
	// Deploy review 2026-11-10 (E1): the download, scans and publish run
	// under the upload commit's size-scaled bound, not the 30 s
	// deploy-submission budget.
	if e.gh.streamDeadline.IsZero() || time.Until(e.gh.streamDeadline) <= api.RequestBudgetMax {
		t.Errorf("source fetch deadline in %v, want more than RequestBudgetMax (%v)", time.Until(e.gh.streamDeadline), api.RequestBudgetMax)
	}

	// Confirm the deployment row carries Kind=github + CommitSHA +
	// SourceURL=github://… — same shape as the githubd bridge.
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil {
		t.Fatalf("ListDeploymentsForApp: %v", err)
	}
	if len(deps) != 1 {
		t.Fatalf("deployment count = %d, want 1", len(deps))
	}
	dep := deps[0]
	if dep.CommitSHA != sha40 {
		t.Errorf("CommitSHA = %q, want %q", dep.CommitSHA, sha40)
	}
	if dep.SourceURL != "github://onebox-faas/hello@"+sha40 {
		t.Errorf("SourceURL = %q, want %s", dep.SourceURL, "github://onebox-faas/hello@"+sha40)
	}
	// Raw token MUST NOT appear anywhere on the wire.
	if bytes.Contains(rec.Body.Bytes(), []byte("gh_tok_test")) {
		t.Errorf("response body leaked install token; body=%s", rec.Body)
	}

	// Audit row pins: kind=deploy.source_ref, payload carries
	// repo/ref/source_sha/install_id WITHOUT the raw install token.
	// Mirrors handlers_audit_test.go::TestAuditEvents_AppDeployedEmitsEvent
	// but on the new kind.
	rows, err := e.store.ListEvents(context.Background(), e.acctID, 0)
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	var row *state.Event
	for i := range rows {
		if rows[i].Kind == "deploy.source_ref" {
			row = &rows[i]
			break
		}
	}
	if row == nil {
		t.Fatalf("no deploy.source_ref audit row; events=%+v", rows)
	}
	var data map[string]any
	if err := json.Unmarshal(row.Data, &data); err != nil {
		t.Fatalf("Data not valid JSON: %v", err)
	}
	if data["repo"] != "onebox-faas/hello" {
		t.Errorf("audit.repo = %v, want onebox-faas/hello", data["repo"])
	}
	if data["ref"] != sha40 {
		t.Errorf("audit.ref = %v, want %s", data["ref"], sha40)
	}
	if data["source_sha"] != sha40 {
		t.Errorf("audit.source_sha = %v, want %s", data["source_sha"], sha40)
	}
	if id, ok := data["install_id"].(float64); !ok || int64(id) != 7777 {
		t.Errorf("audit.install_id = %v, want 7777", data["install_id"])
	}
	// Raw install token MUST NOT appear anywhere in the audit row.
	if bytes.Contains(row.Data, []byte("gh_tok_test")) {
		t.Errorf("audit payload leaked install token; data=%s", row.Data)
	}
}

func TestSourceRef_AppliesArchiveManifest(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `triggers:
  - kind: cron
    app: x
    schedule: "0 3 * * *"
    path: /cleanup
  - kind: queue
    app: x
    slug: jobs
    config:
      mode: queue
workflows:
  - name: process_order
    trigger:
      type: manual
    steps:
      - name: charge
        run: charge_order
scaling:
  min_instances: 1
  max_instances: 3
  target:
    metric: rps
    value: 10
release:
  command: bundle exec rails db:migrate
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	crons, err := e.store.ListCronsForApp(context.Background(), e.appID)
	if err != nil || len(crons) != 0 {
		t.Fatalf("crons = %d, err=%v; want none before deployment readiness", len(crons), err)
	}
	triggers, err := e.store.ListTriggersForApp(context.Background(), e.appID)
	if err != nil || len(triggers) != 1 || triggers[0].Slug != "jobs" {
		t.Fatalf("triggers = %+v, err=%v; want queue/jobs", triggers, err)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 1 {
		t.Fatalf("deployments = %d, err=%v; want one", len(deps), err)
	}
	if err := e.store.UpdateDeploymentStatus(t.Context(), deps[0].ID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
	if changes, err := e.store.ReconcileDeploymentCrons(t.Context()); err != nil || len(changes) != 1 {
		t.Fatalf("activation changes=%v err=%v", changes, err)
	}
	if crons, err := e.store.ListCronsForApp(t.Context(), e.appID); err != nil || len(crons) != 1 {
		t.Fatalf("ready crons=%v err=%v", crons, err)
	}
	if !bytes.Contains(deps[0].Workflows, []byte("process_order")) {
		t.Fatalf("workflows = %s, want archive workflow", deps[0].Workflows)
	}
	if len(deps[0].ReleaseCommand) != 1 || deps[0].ReleaseCommand[0] != "bundle exec rails db:migrate" || !deps[0].ReleaseCommandShell {
		t.Fatalf("release command = %v shell=%v", deps[0].ReleaseCommand, deps[0].ReleaseCommandShell)
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if updated.ScalingPolicy == nil {
		t.Fatal("scaling policy = nil, want archive-declared policy")
	}
	if updated.ScalingPolicy.MinInstances != 1 || updated.ScalingPolicy.MaxInstances != 3 {
		t.Fatalf("scaling policy = %+v, want min=1 max=3", updated.ScalingPolicy)
	}
	if updated.ScalingPolicy.Target == nil || updated.ScalingPolicy.Target.Metric != "rps" || updated.ScalingPolicy.Target.Value != 10 {
		t.Fatalf("scaling target = %+v, want rps/10", updated.ScalingPolicy.Target)
	}
}

func TestSourceRef_PersistsPrimaryWorkloadManifestDependencies(t *testing.T) {
	withTestSidecarRecipient(t)

	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `main_depends_on:
  - name: proxy
    condition: healthy
companions:
  - name: proxy
    image: registry.example.com/proxy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    startup_probe:
      tcp_socket:
        port: 8081
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
		Healthcheck: &api.DeploymentHealthcheck{GRPC: &api.DeploymentGRPCHealthcheck{Service: "audit.Echo"}},
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	deployment, err := e.store.LatestDeployment(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("LatestDeployment: %v", err)
	}
	var probe api.DeploymentHealthcheck
	if err := json.Unmarshal(deployment.OverrideHealthcheck, &probe); err != nil || probe.GRPC == nil || probe.GRPC.Service != "audit.Echo" {
		t.Fatalf("manifest dependencies dropped explicit probe: %s (%v)", deployment.OverrideHealthcheck, err)
	}
	var dependencies []api.WorkloadDependency
	if err := json.Unmarshal(deployment.OverrideMainDependsOn, &dependencies); err != nil {
		t.Fatalf("unmarshal OverrideMainDependsOn %q: %v", deployment.OverrideMainDependsOn, err)
	}
	if len(dependencies) != 1 || dependencies[0].Name != "proxy" || dependencies[0].Condition != api.WorkloadDependencyHealthy {
		t.Fatalf("OverrideMainDependsOn = %+v, want proxy/healthy", dependencies)
	}
	if len(deployment.Sidecars) == 0 {
		t.Fatal("Sidecars is empty; the declared proxy companion was not persisted")
	}
}

func TestSourceRef_PinsProcfileReleaseCommand(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithEntries(t, map[string]string{
		"gregale-source-main/index.js": "console.log('ok')\n",
		"gregale-source-main/Procfile": "web: node index.js\nrelease: npm run migrate\n",
	}))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	deployment, err := e.store.LatestDeployment(context.Background(), e.appID)
	if err != nil {
		t.Fatal(err)
	}
	if len(deployment.ReleaseCommand) != 1 || deployment.ReleaseCommand[0] != "npm run migrate" || !deployment.ReleaseCommandShell {
		t.Fatalf("release command = %v shell=%v", deployment.ReleaseCommand, deployment.ReleaseCommandShell)
	}
}

func TestSourceRef_NoTriggersStillDeploysWorkflows(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `triggers:
  - kind: cron
    app: x
    schedule: "0 3 * * *"
    path: /cleanup
workflows:
  - name: process_order
    steps:
      - name: charge
        run: charge_order
scaling:
  min_instances: 1
  max_instances: 2
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567", NoTriggers: true,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	crons, _ := e.store.ListCronsForApp(context.Background(), e.appID)
	if len(crons) != 0 {
		t.Fatalf("crons = %d, want 0 with no_triggers", len(crons))
	}
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 1 || !bytes.Contains(deps[0].Workflows, []byte("process_order")) {
		t.Fatalf("workflows not persisted with no_triggers: %+v", deps)
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if updated.ScalingPolicy == nil || updated.ScalingPolicy.MinInstances != 1 || updated.ScalingPolicy.MaxInstances != 2 {
		t.Fatalf("scaling policy = %+v, want min=1 max=2 even with no_triggers", updated.ScalingPolicy)
	}
}

func TestSourceRef_ScalingPlanGateFailsBeforeEnqueue(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanFree, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `scaling:
  max_instances: 1
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusForbidden || bodyCode(t, rec) != api.CodePlanMaxInstancesNotAllowed {
		t.Fatalf("status/code = %d/%q, want 403/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodePlanMaxInstancesNotAllowed, rec.Body)
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if updated.ScalingPolicy != nil {
		t.Fatalf("scaling policy = %+v, want unchanged after plan rejection", updated.ScalingPolicy)
	}
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 0 {
		t.Fatalf("deployment count = %d, want 0 after plan rejection", len(deps))
	}
}

func TestSourceRef_ScalingRollsBackWhenAcceptanceFails(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	prior := &state.ScalingPolicy{
		MinInstances:      2,
		MaxInstances:      4,
		ScaleOutCooldownS: 10,
		ScaleInCooldownS:  120,
		Target:            &state.ScalingTarget{Metric: "rps", Value: 20},
	}
	if _, err := e.store.UpdateApp(context.Background(), e.appID, state.UpdateAppParams{
		ScalingPolicy: prior, SetScalingPolicy: true,
	}); err != nil {
		t.Fatalf("seed prior scaling policy: %v", err)
	}
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `scaling:
  min_instances: 1
  max_instances: 3
  target:
    metric: rps
    value: 10
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567", Tag: "not-a-valid-tag",
	})
	if rec.Code != http.StatusUnprocessableEntity || bodyCode(t, rec) != api.CodeValidation {
		t.Fatalf("status/code = %d/%q, want 422/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeValidation, rec.Body)
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if !scalingPoliciesEqual(updated.ScalingPolicy, prior) {
		t.Fatalf("scaling policy after rollback = %+v, want %+v", updated.ScalingPolicy, prior)
	}
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 0 {
		t.Fatalf("deployment count = %d, want 0 after acceptance failure", len(deps))
	}
}

// A git or API deploy applies gregale.yaml lifecycle hooks as the CLI does;
// before this the server dropped them, so a starter deployed from git ran with
// neither its snapshot drain nor its restore reconnect.
func TestSourceRef_AppliesArchiveLifecycleHooks(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	manifest := `lifecycle:
  before_checkpoint:
    path: /internal/before-checkpoint
    timeout_ms: 2000
  after_restore:
    path: /internal/after-restore
    timeout_ms: 2000
`
	live, err := e.store.CreateDeployment(context.Background(), state.Deployment{
		AppID: e.appID, Kind: state.DeploymentKindImage, Status: state.DeployLive,
		ImageDigest: "sha256:deadbeefcafebabe1234567890abcdef1234567890abcdef1234567890abcdef",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 { // A repeat deploy with the same hooks is a no-op update.
		snapshot, err := e.store.CreateSnapshot(context.Background(), state.Snapshot{
			DeploymentID: live.ID, Tier: state.SnapshotTierInit, FCVersion: "test", StorageKey: []string{"snap/init-first", "snap/init-repeat"}[i],
		})
		if err != nil {
			t.Fatal(err)
		}
		e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, manifest))}
		rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
			Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
		})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("deploy %d: status = %d, want 202; body=%s", i, rec.Code, rec.Body)
		}
		// Adding before_checkpoint retires snapshots captured without it, as
		// PATCH does; an unchanged hook keeps the current capture.
		latest, err := e.store.LatestSnapshotForTier(context.Background(), live.ID, state.SnapshotTierInit)
		if reusable := err == nil && latest.ID == snapshot.ID; reusable != (i == 1) {
			t.Fatalf("deploy %d: snapshot reusable = %v (err=%v)", i, reusable, err)
		}
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if hook := updated.Manifest.BeforeCheckpoint; hook == nil || hook.Path != "/internal/before-checkpoint" || hook.TimeoutMS != 2000 {
		t.Fatalf("before_checkpoint = %+v, want the archive hook", hook)
	}
	if hook := updated.Manifest.AfterRestore; hook == nil || hook.Path != "/internal/after-restore" || hook.TimeoutMS != 2000 {
		t.Fatalf("after_restore = %+v, want the archive hook", hook)
	}
}

func TestSourceRef_LifecycleRollsBackWhenAcceptanceFails(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	prior, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	seeded := prior.Manifest
	seeded.AfterRestore = &api.AfterRestoreHook{Path: "/old-restore", TimeoutMS: 1000}
	if _, err := e.store.UpdateApp(context.Background(), e.appID, state.UpdateAppParams{Manifest: &seeded}); err != nil {
		t.Fatalf("seed prior hook: %v", err)
	}
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `lifecycle:
  after_restore:
    path: /internal/after-restore
    timeout_ms: 2000
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567", Tag: "not-a-valid-tag",
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body)
	}
	updated, err := e.store.AppByID(context.Background(), e.appID)
	if err != nil {
		t.Fatalf("AppByID: %v", err)
	}
	if hook := updated.Manifest.AfterRestore; hook == nil || hook.Path != "/old-restore" || hook.TimeoutMS != 1000 {
		t.Fatalf("after_restore after rollback = %+v, want the prior hook", hook)
	}
}

func TestSourceRef_InvalidArchiveManifestFailsBeforeEnqueue(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(buildSourceRefTarGzWithManifest(t, `triggers:
  - kind: cron
    app: x
    schedule: not-a-cron
    path: /cleanup
`))}
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusUnprocessableEntity || bodyCode(t, rec) != CodeAppManifestInvalid {
		t.Fatalf("status/code = %d/%q, want 422/%q; body=%s", rec.Code, bodyCode(t, rec), CodeAppManifestInvalid, rec.Body)
	}
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 0 {
		t.Fatalf("deployment accepted invalid archive manifest: %d rows", len(deps))
	}
}

// TestSourceRef_BranchUsesResolvedSHA pins the provenance boundary:
// a mutable branch ref is accepted only when githubd returns a canonical
// commit SHA, and the deployment stores the SHA rather than the branch.
func TestSourceRef_BranchUsesResolvedSHA(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	const resolvedSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.streamSHA = resolvedSHA
	e.gh.branchSHA = resolvedSHA
	e.gh.branchFound = true

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello",
		Ref:  "release/2026-q3",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.streamRef != "release/2026-q3" {
		t.Fatalf("stream ref = %q, want branch ref", e.gh.streamRef)
	}
	if e.gh.branchRepo != "onebox-faas/hello" || e.gh.branchName != "release/2026-q3" {
		t.Fatalf("branch lookup = %s@%s, want requested repo and branch", e.gh.branchRepo, e.gh.branchName)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil {
		t.Fatalf("ListDeploymentsForApp: %v", err)
	}
	if len(deps) != 1 {
		t.Fatalf("deployment count = %d, want 1", len(deps))
	}
	if deps[0].CommitSHA != resolvedSHA {
		t.Errorf("CommitSHA = %q, want resolved %q", deps[0].CommitSHA, resolvedSHA)
	}
	if deps[0].SourceURL != "github://onebox-faas/hello@"+resolvedSHA {
		t.Errorf("SourceURL = %q, want canonical SHA", deps[0].SourceURL)
	}
	if deps[0].GitHubSourceRef != "release/2026-q3" || deps[0].GitHubInstallationID != 7777 {
		t.Errorf("branch provenance = (%q, %d), want (release/2026-q3, 7777)", deps[0].GitHubSourceRef, deps[0].GitHubInstallationID)
	}
}

func TestSourceRef_PinnedSHAWithSourceBranchRetainsFreshnessFence(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	const commit = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.streamSHA = commit
	e.gh.branchSHA = commit
	e.gh.branchFound = true

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: commit, SourceBranch: "release/2026-q3",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.branchCalls != 1 || e.gh.branchName != "release/2026-q3" {
		t.Fatalf("branch verification = %d calls for %q, want one source branch check", e.gh.branchCalls, e.gh.branchName)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 1 {
		t.Fatalf("deployments = %d, err=%v; want one", len(deps), err)
	}
	if deps[0].GitHubSourceRef != "release/2026-q3" || deps[0].GitHubInstallationID != 7777 {
		t.Fatalf("branch provenance = (%q, %d), want source branch and installation", deps[0].GitHubSourceRef, deps[0].GitHubInstallationID)
	}
}

func TestSourceRef_PinnedSHAWithMovedSourceBranchIsRejected(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.branchSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	e.gh.branchFound = true

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: e.gh.streamSHA, SourceBranch: "release/2026-q3",
	})
	if rec.Code != http.StatusConflict || bodyCode(t, rec) != api.CodeSourceRefStale {
		t.Fatalf("status/code = %d/%q, want 409/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeSourceRefStale, rec.Body)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 0 {
		t.Fatalf("stale source accepted: deployments=%d err=%v", len(deps), err)
	}
}

func TestSourceRef_PinnedSHAWithDeletedSourceBranchIsRejected(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.branchFound = false

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: e.gh.streamSHA, SourceBranch: "release/2026-q3",
	})
	if rec.Code != http.StatusConflict || bodyCode(t, rec) != api.CodeSourceRefStale {
		t.Fatalf("status/code = %d/%q, want 409/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeSourceRefStale, rec.Body)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 0 {
		t.Fatalf("deleted source branch accepted: deployments=%d err=%v", len(deps), err)
	}
}

func TestSourceRef_PinnedSHAWithUnavailableSourceBranchFailsClosed(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.branchErr = errors.New("GitHub unavailable")

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: e.gh.streamSHA, SourceBranch: "release/2026-q3",
	})
	if rec.Code != http.StatusServiceUnavailable || bodyCode(t, rec) != api.CodeSourceRefUnavailable {
		t.Fatalf("status/code = %d/%q, want 503/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeSourceRefUnavailable, rec.Body)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 0 {
		t.Fatalf("unverified source accepted: deployments=%d err=%v", len(deps), err)
	}
}

func TestSourceRef_SourceBranchRequiresPinnedCommit(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "main", SourceBranch: "release/2026-q3",
	})
	if rec.Code != http.StatusBadRequest || bodyCode(t, rec) != api.CodeValidation {
		t.Fatalf("status/code = %d/%q, want 400/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeValidation, rec.Body)
	}
	if e.gh.streamCalls != 0 {
		t.Fatalf("stream calls = %d, want invalid request rejected before fetch", e.gh.streamCalls)
	}
}

func TestSourceRef_UpperHexBranchStillRecordsMutableIntent(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	const resolvedSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.streamSHA = resolvedSHA
	e.gh.branchSHA = resolvedSHA
	e.gh.branchFound = true

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello",
		Ref:  "ABCDEF0",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.branchCalls != 1 || e.gh.branchName != "ABCDEF0" {
		t.Fatalf("branch lookup = %d calls for %q, want 1 call for uppercase branch", e.gh.branchCalls, e.gh.branchName)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 1 {
		t.Fatalf("deployments = %d, err=%v, want 1", len(deps), err)
	}
	if deps[0].GitHubSourceRef != "ABCDEF0" {
		t.Fatalf("GitHubSourceRef = %q, want uppercase branch", deps[0].GitHubSourceRef)
	}
}

func TestSourceRef_BranchLookupUnavailableFailsClosed(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = "abcdef0123456789abcdef0123456789abcdef01"
	e.gh.branchErr = errors.New("GitHub unavailable")

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "main",
	})
	if rec.Code != http.StatusServiceUnavailable || bodyCode(t, rec) != api.CodeSourceRefUnavailable {
		t.Fatalf("status/code = %d/%q, want 503/%q; body=%s", rec.Code, bodyCode(t, rec), api.CodeSourceRefUnavailable, rec.Body)
	}
	if e.gh.streamCalls != 0 {
		t.Fatalf("stream calls = %d, want source fetch to stop after failed branch lookup", e.gh.streamCalls)
	}
}

func TestSourceRef_PinnedSHABypassesBranchLookup(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	commit := strings.Repeat("a", 40)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = commit
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: commit,
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.branchCalls != 0 {
		t.Fatalf("branch lookup calls = %d, want 0 for pinned SHA", e.gh.branchCalls)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 1 {
		t.Fatalf("deployments = %d, err=%v, want 1", len(deps), err)
	}
	if deps[0].GitHubSourceRef != "" || deps[0].GitHubInstallationID != 0 {
		t.Fatalf("pinned SHA has mutable metadata (%q, %d)", deps[0].GitHubSourceRef, deps[0].GitHubInstallationID)
	}
}

func TestSourceRef_ExplicitTagSkipsBranchLookup(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamSHA = strings.Repeat("b", 40)
	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "refs/tags/v1.2.3",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if e.gh.branchCalls != 0 {
		t.Fatalf("branch lookup calls = %d, want 0 for an explicit tag", e.gh.branchCalls)
	}
	deps, err := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if err != nil || len(deps) != 1 {
		t.Fatalf("deployments = %d, err=%v, want 1", len(deps), err)
	}
	if deps[0].GitHubSourceRef != "" || deps[0].GitHubInstallationID != 0 {
		t.Fatalf("explicit tag has mutable metadata (%q, %d)", deps[0].GitHubSourceRef, deps[0].GitHubInstallationID)
	}
}

// TestSourceRef_StreamError pins the 503 mapping when the githubd
// gRPC returns an Unavailable problem mid-stream.
func TestSourceRef_StreamError(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamErr = api.NewProblem(503, api.CodeSourceRefUnavailable, "githubd unavailable", "down")

	rec := e.post(t, "/v1/apps/x/deployments/source-ref",
		api.SourceRefDeployRequest{Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567"})

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if got := bodyCode(t, rec); got != api.CodeSourceRefUnavailable {
		t.Errorf("code = %q, want %q", got, api.CodeSourceRefUnavailable)
	}
	// No deployment row written on a 503.
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 0 {
		t.Errorf("deployment row written on 503 (%d); want 0", len(deps))
	}
}

// TestSourceRef_MidStreamErrorMapsToUnavailable pins the error path where
// githubd has already delivered bytes before the gRPC stream fails. The pipe
// reader reports a local copy error first, but the terminal stream problem
// must win so clients can retry instead of treating the response as a bad
// tarball.
func TestSourceRef_MidStreamErrorMapsToUnavailable(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = &sourceRefFailingReader{data: e.tarball}
	e.gh.streamStatsErr = api.ErrSourceRefUnavailable("githubd stream failed")

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567",
	})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503; body=%s", rec.Code, rec.Body)
	}
	if got := bodyCode(t, rec); got != api.CodeSourceRefUnavailable {
		t.Errorf("code = %q, want %q", got, api.CodeSourceRefUnavailable)
	}
}

// TestSourceRef_CapTrip pins the 413 mapping when the streaming
// fake stamps truncated=true mid-flight.
func TestSourceRef_CapTrip(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}
	e.gh.streamTruncate = true
	e.gh.streamBytes = int64(len(e.tarball))

	rec := e.post(t, "/v1/apps/x/deployments/source-ref",
		api.SourceRefDeployRequest{Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567"})
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}
	if got := bodyCode(t, rec); got != api.CodeSourceTooLarge {
		t.Errorf("code = %q, want %q", got, api.CodeSourceTooLarge)
	}
}

// TestSourceRef_UnsupportedFormat pins the 400 validation branch
// for a forward-compat field that's not yet wired.
func TestSourceRef_UnsupportedFormat(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	rec := e.post(t, "/v1/apps/x/deployments/source-ref", api.SourceRefDeployRequest{
		Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567", Format: "git-archive",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body)
	}
}

// TestSourceRef_Idempotency pins the Idempotent-Replayed contract:
// a re-POST with the same Idempotency-Key returns the cached
// response WITHOUT minting a fresh install token or streaming the
// tarball again.
func TestSourceRef_Idempotency(t *testing.T) {
	e := newSourceRefTestServer(t, api.PlanPro, "x", 7777)
	e.gh.streamBody = nopReadCloser{bytes.NewReader(e.tarball)}

	body := api.SourceRefDeployRequest{Repo: "onebox-faas/hello", Ref: "0123456789abcdef0123456789abcdef01234567"}

	// First POST — fresh mint/stream, 202. Stamp the Idempotency-Key
	// so the idempotency middleware records the response.
	first := e.postWithIdempotency(t, "/v1/apps/x/deployments/source-ref", body, "ci-build-attempt-1")
	if first.Code != http.StatusAccepted {
		t.Fatalf("first POST status = %d, want 202; body=%s", first.Code, first.Body)
	}

	// Second POST with the same Idempotency-Key — cached response,
	// Idempotent-Replayed: true.
	rec := e.postWithIdempotency(t, "/v1/apps/x/deployments/source-ref", body, "ci-build-attempt-1")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("second POST status = %d, want 202; body=%s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Idempotent-Replayed") != "true" {
		t.Errorf("missing Idempotent-Replayed: true header; got %q",
			rec.Header().Get("Idempotent-Replayed"))
	}
	if e.gh.mintCalls != 0 {
		t.Errorf("mintCalls = %d after replay, want 0 (githubd owns token minting)", e.gh.mintCalls)
	}
	if e.gh.streamCalls != 1 {
		t.Errorf("streamCalls = %d after replay, want 1 (no re-stream)", e.gh.streamCalls)
	}
	deps, _ := e.store.ListDeploymentsForApp(context.Background(), e.appID, 0, 0)
	if len(deps) != 1 {
		t.Errorf("deployment count = %d, want 1 (replay must NOT create a new row)", len(deps))
	}
}

func actionsReplayFixture(t *testing.T, manifest string) (sourceRefTestEnv, state.Account, state.App, state.GitHubPushRunIdentity, func(int)) {
	t.Helper()
	t.Setenv("FAAS_STORAGE_BACKEND", "local")
	e := newSourceRefTestServer(t, api.PlanPro, "fixture", 7777)
	ctx := t.Context()
	acct, err := e.store.AccountByID(ctx, e.acctID)
	if err != nil {
		t.Fatal(err)
	}
	app, err := e.store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "push-replay", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	const repo = "onebox-faas/hello"
	run := state.GitHubPushRunIdentity{RepositoryID: 22, RunID: 11, Attempt: 1, Branch: "main", Commit: strings.Repeat("a", 40)}
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{
		AccountID: acct.ID, AppID: app.ID, BindingID: "push-replay", RepoFullName: repo,
		InstallID: 7777, OwnerID: 7, RepoID: run.RepositoryID, ProductionBranch: run.Branch,
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetGitHubAppProductionTrigger(ctx, app.ID, acct.ID, state.ProductionTriggerActions); err != nil {
		t.Fatal(err)
	}
	ctx = authmw.WithPrincipal(ctx, acct, &state.APIKey{AppID: app.ID, AccountID: acct.ID, GitHubPush: run, Scopes: api.ScopesAdminOnly}, nil)
	e.gh.branchFound, e.gh.branchSHA, e.gh.streamSHA = true, run.Commit, run.Commit
	archive := buildSourceRefTarGzWithManifest(t, manifest)
	body, err := json.Marshal(api.SourceRefDeployRequest{Repo: repo, Ref: run.Commit, SourceBranch: run.Branch})
	if err != nil {
		t.Fatal(err)
	}
	submit := func(want int) {
		t.Helper()
		e.gh.streamBody, e.gh.streamBytes = nopReadCloser{bytes.NewReader(archive)}, int64(len(archive))
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/apps/push-replay/deployments/source-ref", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.SetPathValue("slug", app.Slug)
		rec := httptest.NewRecorder()
		e.srv.handleSourceRefDeploy(rec, req, acct)
		if rec.Code != want {
			t.Fatalf("submit = %d %s", rec.Code, rec.Body)
		}
	}
	return e, acct, app, run, submit
}

func TestSourceRef_ActionsResumeBuildAccess(t *testing.T) {
	for _, dark := range []bool{false, true} {
		e, _, app, run, submit := actionsReplayFixture(t, "access: public\n")
		id, build := apidsource.OperationIDs(run.OperationID(), app.ID)
		// Simulate a stop after CreateDeployment but before CreateBuildWithID.
		_, err := e.store.CreateDeployment(t.Context(), state.Deployment{
			ID: id, AppID: app.ID, CommitSHA: run.Commit, Kind: state.DeploymentKindGitHub,
			Status: state.DeployPending, TrafficPercentExplicit: dark,
		})
		if err != nil {
			t.Fatal(err)
		}
		submit(http.StatusAccepted)
		if d, err := e.store.DeploymentByID(t.Context(), id); err != nil || d.BuildID != build {
			t.Fatalf("resumed build = %q, %v", d.BuildID, err)
		}
		got, err := e.store.AppByID(t.Context(), app.ID)
		if err != nil || dark && got.ManifestAccess() != app.ManifestAccess() ||
			!dark && (got.Manifest.DeclaredAccess != api.ServiceAccessPublic || got.RequireAuthn || got.PublicAuthMode != api.AppPublicAuthModeOpen) {
			t.Fatalf("resumed access (dark=%v) = %+v, %v", dark, got.ManifestAccess(), err)
		}
	}
}

func TestSourceRef_ActionsReplayPreservesNewerSettings(t *testing.T) {
	e, acct, app, run, submit := actionsReplayFixture(t, "scaling:\n  min_instances: 1\n  max_instances: 3\n  target: {metric: rps, value: 10}\n")
	ctx := t.Context()
	id, build := apidsource.OperationIDs(run.OperationID(), app.ID)
	claim, err := e.store.BeginDelivery(ctx, id, build, nil)
	if err != nil {
		t.Fatal(err)
	}
	submit(api.ErrCapacity("busy").Status)
	if got, err := e.store.AppByID(ctx, app.ID); err != nil || got.ScalingPolicyRevision != app.ScalingPolicyRevision {
		t.Fatalf("busy operation wrote settings: %d, %v", got.ScalingPolicyRevision, err)
	}
	if err := e.store.ReleaseDelivery(ctx, claim); err != nil {
		t.Fatal(err)
	}
	submit(http.StatusAccepted)
	if d, err := e.store.DeploymentByID(ctx, id); err != nil || d.BuildID != build {
		t.Fatalf("expected a verified Actions deployment: %+v, %v", d, err)
	}
	current, err := e.store.AppByID(ctx, app.ID)
	if err != nil || current.ScalingPolicy == nil || current.ScalingPolicy.MaxInstances != 3 {
		t.Fatalf("initial scaling = %+v, %v", current.ScalingPolicy, err)
	}
	newer := *current.ScalingPolicy
	newer.MaxInstances = 4
	if _, err := e.store.UpdateApp(ctx, app.ID, state.UpdateAppParams{SetScalingPolicy: true, ScalingPolicy: &newer}); err != nil {
		t.Fatal(err)
	}
	submit(http.StatusAccepted)
	if got, err := e.store.AppByID(ctx, app.ID); err != nil || !scalingPoliciesEqual(got.ScalingPolicy, &newer) {
		t.Fatalf("replay overwrote updated scaling = %+v, %v", got.ScalingPolicy, err)
	}
	if rate, err := e.store.ReadAccountDeployRate(ctx, acct.ID, acct.Plan.DeploysPerHour(), time.Now()); err != nil || rate.Used != 1 {
		t.Fatalf("replay charged quota: %+v, %v", rate, err)
	}
}
