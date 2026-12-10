package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewVerificationRejectsChangedHeadAndScopesOIDC(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store := *e.Store()
	account := (*e.Acct()).ID
	if _, err := store.CreateApp(t.Context(), state.App{AccountID: account, Slug: "api", Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128}); err != nil {
		t.Fatal(err)
	}
	root := apidserver.SeedPreviewAppForTest(t, e, "pr-42-api", "api", 42)
	other := apidserver.SeedPreviewAppForTest(t, e, "pr-43-api", "api", 43)
	head := strings.Repeat("a", 40)
	nextHead := strings.Repeat("b", 40)
	pinnedHead := strings.Repeat("c", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/api", PRNumber: 42,
		CommitSHA: head, RootAppID: root.ID, MemberAppIDs: []string{root.ID}}
	if err := store.PutPRPreviewSet(t.Context(), set); err != nil {
		t.Fatal(err)
	}
	create := func(sha string) state.Deployment {
		t.Helper()
		dep, err := store.CreateDeployment(t.Context(), state.Deployment{AppID: root.ID, Kind: state.DeploymentKindPreview, CommitSHA: sha, Status: state.DeployLive, PRNumber: 42, SourceURL: "github://octo/api@" + sha,
			StageState: json.RawMessage(`{"history":[{"name":"readiness","status":"completed"}]}`)})
		if err != nil {
			t.Fatal(err)
		}
		return dep
	}
	old, current := create(head), create(nextHead)
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got api.DeploymentResponseCheckRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.AppID != root.ID || got.Path != "/items/5" {
			t.Errorf("application check target = %+v (%v)", got, err)
		}
		deployment := r.URL.Query().Get("deployment_id")
		if r.Header.Get("Authorization") != "" || r.URL.Path != "/v1/internal/apps/pr-42-api/response-check" {
			t.Errorf("unexpected gateway request: %s", r.URL)
		}
		if calls.Add(1) == 1 {
			if deployment != old.ID {
				t.Errorf("first probe = %s, want %s", deployment, old.ID)
			}
			replacement := set
			replacement.CommitSHA = nextHead
			if err := store.PutPRPreviewSet(r.Context(), replacement); err != nil {
				t.Error(err)
			}
		} else if deployment != current.ID {
			t.Errorf("next probe = %s, want %s", deployment, current.ID)
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: root.ID, DeploymentID: deployment, Scope: api.DefaultEnvScope,
			InstanceID: uuid.NewString(), HTTPStatus: 200, Body: "private application response"})
	}))
	defer gateway.Close()
	(*e.S()).WithGatewaydControlURL(gateway.URL)
	mint := func(scope string) map[string]string {
		t.Helper()
		token, hash, err := api.GenerateOIDCKey()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.InsertOIDCExchangedToken(t.Context(), &state.OIDCExchangedToken{
			AccountID: account, AppID: root.ID, TokenHash: hash, Scopes: []string{scope}, ExpiresAt: time.Now().Add(time.Minute),
			IssuerURL: "https://token.actions.githubusercontent.com", Subject: "repo:octo/api:pull_request",
		}); err != nil {
			t.Fatal(err)
		}
		return map[string]string{"Authorization": "Bearer " + token}
	}
	request := api.PreviewVerificationRequest{CommitSHA: head, Path: "/items/5", ParentApp: "api"}
	endpoint := "/v1/preview/" + root.Slug + "/verify"
	token := mint(api.ScopePreviewsVerify)
	for _, tc := range []struct {
		method string
		url    string
		header map[string]string
		code   int
	}{
		{http.MethodPost, endpoint, mint(api.ScopePreviewsRead), http.StatusForbidden},
		{http.MethodPost, "/v1/preview/" + other.Slug + "/verify", token, http.StatusNotFound},
		{http.MethodPost, "/v1/preview/api/verify", token, http.StatusNotFound},
		{http.MethodGet, "/v1/apps/" + root.Slug, token, http.StatusForbidden},
	} {
		if got := e.Do(t, tc.method, tc.url, request, tc.header); got.Code != tc.code {
			t.Fatalf("scope check for %s = %d %s, want %d", tc.url, got.Code, got.Body.String(), tc.code)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("a refused request reached the gateway")
	}
	stale := e.Do(t, http.MethodPost, endpoint, request, token)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "preview_verification_target_changed") {
		t.Fatalf("stale probe = %d %s", stale.Code, stale.Body.String())
	}
	persisted, err := store.GetPRPreviewSet(t.Context(), set.InstallationID, set.RepoFullName, set.PRNumber)
	if err != nil || persisted.ResponseVerification.DeploymentID != "" {
		t.Fatalf("stale verification was recorded: %+v %v", persisted, err)
	}
	request.CommitSHA = nextHead
	request.DeploymentID = old.ID
	mismatch := e.Do(t, http.MethodPost, endpoint, request, token)
	if mismatch.Code != http.StatusConflict || calls.Load() != 1 {
		t.Fatalf("replacement was probed: %d %s", mismatch.Code, mismatch.Body.String())
	}
	request.DeploymentID = current.ID
	rec := e.Do(t, http.MethodPost, endpoint, request, token)
	var proof api.PreviewVerificationResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &proof) != nil || !proof.Verified ||
		proof.CommitSHA != nextHead || proof.DeploymentID != current.ID || proof.HTTPStatus != http.StatusOK ||
		!strings.HasPrefix(proof.ReviewURL, "https://api.") ||
		!strings.HasSuffix(proof.ReviewURL, "/deployments/"+current.ID+"#preview-response") ||
		proof.CheckedPath != "/items/5" || strings.Contains(rec.Body.String(), "private application response") || calls.Load() != 2 {
		t.Fatalf("verification = %d %s, gateway calls = %d", rec.Code, rec.Body.String(), calls.Load())
	}
	persisted, err = store.GetPRPreviewSet(t.Context(), set.InstallationID, set.RepoFullName, set.PRNumber)
	if err != nil || persisted.ResponseVerification.DeploymentID != current.ID {
		t.Fatalf("current verification was not recorded: %+v %v", persisted, err)
	}

	// Only the worker changed. The new PR head still selects the root that
	// answered the previous check, but must retain both head identities.
	ctx := t.Context()
	sibling := apidserver.SeedPreviewAppForTest(t, e, "pr-42-worker", "worker", 42)
	set.CommitSHA = pinnedHead
	set.MemberAppIDs = append(set.MemberAppIDs, sibling.ID)
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(ctx, state.Deployment{
		AppID: sibling.ID, Kind: state.DeploymentKindPreview, CommitSHA: pinnedHead, Status: state.DeployLive,
	}); err != nil {
		t.Fatal(err)
	}
	pins := state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: pinnedHead}
	if err := store.PinPRPreviewMembers(ctx, pins, map[string]string{root.ID: nextHead}); err != nil {
		t.Fatal(err)
	}
	selector := api.PreviewReleaseSelector{Repository: set.RepoFullName, CommitSHA: pinnedHead, App: "api"}
	follow := e.Do(t, http.MethodGet, "/v1/releases/rebuild-lookup?app=api&repo=octo%2Fapi&commit_sha="+pinnedHead, nil, nil)
	var lookup api.PreviewReleaseLookup
	if follow.Code != http.StatusOK || json.Unmarshal(follow.Body.Bytes(), &lookup) != nil || !lookup.Matches(selector) ||
		lookup.Preview == nil || lookup.Preview.DeploymentID != current.ID || lookup.Preview.CommitSHA != nextHead ||
		lookup.Preview.PRHeadSHA != pinnedHead || lookup.Preview.Readiness != api.PreviewReadinessReady || lookup.Preview.Verification != nil ||
		!strings.HasPrefix(lookup.SourceURL, "https://api.") ||
		!strings.HasSuffix(lookup.SourceURL, "?preview_head="+pinnedHead+"#preview-response") {
		t.Fatalf("lookup before verification: %d %s", follow.Code, follow.Body.String())
	}
	assertUnverifiedLink := func(link, head string) {
		t.Helper()
		review := e.Do(t, http.MethodGet, "/v1/releases/rebuild-lookup?url="+url.QueryEscape(link), nil, nil)
		var reopened api.ReleaseRebuildLookup
		if review.Code != http.StatusOK || json.Unmarshal(review.Body.Bytes(), &reopened) != nil ||
			reopened.Preview == nil || reopened.Preview.PRHeadSHA != head ||
			reopened.Preview.DeploymentID != current.ID || reopened.Preview.Verification != nil {
			t.Fatalf("reopening the unverified head returned %d %s", review.Code, review.Body.String())
		}
	}
	assertUnverifiedLink(lookup.SourceURL, pinnedHead)
	assertUnverifiedLink(strings.Replace(lookup.SourceURL, "https://api.", "https://", 1), pinnedHead)
	request.CommitSHA = pinnedHead
	rec = e.Do(t, http.MethodPost, endpoint, request, token)
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &proof) != nil ||
		!proof.Matches(root.Slug, pinnedHead, current.ID) || !proof.Verified ||
		!strings.HasSuffix(proof.ReviewURL, "?preview_head="+pinnedHead+"#preview-response") || calls.Load() != 3 {
		t.Fatalf("pinned verification = %d %s, gateway calls = %d", rec.Code, rec.Body.String(), calls.Load())
	}
	persisted, err = store.GetPRPreviewSet(ctx, set.InstallationID, set.RepoFullName, set.PRNumber)
	if err != nil || !persisted.ResponseVerification.Matches(root.Slug, pinnedHead, current.ID) {
		t.Fatalf("verification was not recorded for the pinned head: %+v %v", persisted, err)
	}
	status := e.Do(t, http.MethodGet, "/v1/preview/"+root.Slug+"/environment", nil, nil)
	var environment api.PreviewEnvironmentStatusResponse
	if status.Code != http.StatusOK || json.Unmarshal(status.Body.Bytes(), &environment) != nil ||
		environment.Diagnosis == nil || environment.Diagnosis.VerificationStatus != api.PreviewVerificationVerified ||
		environment.Diagnosis.Verification == nil || environment.Diagnosis.Verification.ReviewURL != proof.ReviewURL {
		t.Fatalf("verification missing from environment diagnosis: %d %s", status.Code, status.Body.String())
	}
	deployment, err := store.DeploymentByID(ctx, current.ID)
	var stages state.StageState
	if err != nil || json.Unmarshal(deployment.StageState, &stages) != nil || stages.PreviewVerification == nil ||
		!stages.PreviewVerification.Matches(root.Slug, nextHead, current.ID) {
		t.Fatalf("verification for the old head was overwritten: %s (%v)", deployment.StageState, err)
	}
	unverifiedHead := strings.Repeat("d", 40)
	set.CommitSHA = unverifiedHead
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	pins.CommitSHA = unverifiedHead
	if err := store.PinPRPreviewMembers(ctx, pins, map[string]string{root.ID: nextHead}); err != nil {
		t.Fatal(err)
	}
	set.CommitSHA = strings.Repeat("e", 40)
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	archived := e.Do(t, http.MethodGet, "/v1/releases/rebuild-lookup?app=api&repo=octo%2Fapi&commit_sha="+unverifiedHead+"&deployment_id="+current.ID, nil, nil)
	var resumed api.PreviewReleaseLookup
	selector.CommitSHA, selector.DeploymentID = unverifiedHead, current.ID
	if archived.Code != http.StatusOK || json.Unmarshal(archived.Body.Bytes(), &resumed) != nil || !resumed.Matches(selector) ||
		resumed.Preview == nil || resumed.Preview.CommitSHA != nextHead || resumed.Preview.PRHeadSHA != unverifiedHead ||
		resumed.Preview.Verification != nil || resumed.Preview.Readiness != api.PreviewReadinessSuperseded {
		t.Fatalf("resume without a receipt after another push: %d %s", archived.Code, archived.Body.String())
	}
	assertUnverifiedLink(resumed.SourceURL, unverifiedHead)
	review := e.Do(t, http.MethodGet, "/v1/releases/rebuild-lookup?url="+url.QueryEscape(proof.ReviewURL), nil, nil)
	var reopened api.ReleaseRebuildLookup
	if review.Code != http.StatusOK || json.Unmarshal(review.Body.Bytes(), &reopened) != nil ||
		reopened.Preview == nil || !reopened.Preview.Valid() || reopened.Preview.CommitSHA != nextHead ||
		reopened.Preview.PRHeadSHA != pinnedHead || reopened.Preview.Verification == nil ||
		!reopened.Preview.Verification.Matches(root.Slug, pinnedHead, current.ID) {
		t.Fatalf("reopen after another push: %d %s", review.Code, review.Body.String())
	}
}

func TestPreviewVerificationRechecksRequiredReadinessAfterProbe(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	store, account := *e.Store(), (*e.Acct()).ID
	ctx := t.Context()
	project, err := store.CreateProject(ctx, state.Project{AccountID: account, Slug: "verification", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := store.CreateApp(ctx, state.App{AccountID: account, ProjectID: project.ID, Slug: "pr-42-verification",
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, PreviewOfSlug: "verification", PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	head := strings.Repeat("a", 40)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/verification", PRNumber: 42,
		CommitSHA: head, RootAppID: root.ID, MemberAppIDs: []string{root.ID}}
	if err := store.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: root.ID, Kind: state.DeploymentKindPreview, CommitSHA: head, Status: state.DeployLive})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		policy := state.DefaultGitHubDeployPolicy(project.ID, account)
		policy.PreviewBrowserSpec = "tests/preview.spec.ts"
		if _, err := store.UpsertGitHubDeployPolicy(r.Context(), policy); err != nil {
			t.Error(err)
		}
		_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: root.ID, DeploymentID: dep.ID, Scope: api.DefaultEnvScope, ProjectID: root.ProjectID,
			InstanceID: uuid.NewString(), HTTPStatus: 200})
	}))
	defer gateway.Close()
	(*e.S()).WithGatewaydControlURL(gateway.URL)
	for i := 0; i < 2; i++ {
		out := e.Do(t, http.MethodPost, "/v1/preview/"+root.Slug+"/verify",
			api.PreviewVerificationRequest{CommitSHA: head, Path: "/", DeploymentID: dep.ID}, nil)
		if out.Code != http.StatusConflict || !strings.Contains(out.Body.String(), "preview_not_ready") || calls.Load() != 1 {
			t.Fatalf("verification attempt %d = %d %s, probe count %d", i, out.Code, out.Body.String(), calls.Load())
		}
	}
	current, err := store.GetPRPreviewSet(ctx, set.InstallationID, set.RepoFullName, set.PRNumber)
	if err != nil || current.ResponseVerification.DeploymentID != "" {
		t.Fatalf("recorded a result for an unready preview: %+v (%v)", current.ResponseVerification, err)
	}
}
