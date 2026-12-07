package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestParsePullRequestURL(t *testing.T) {
	const base = "https://github.com/Owner/Repo/pull/"
	for _, link := range []string{base + "42", base + "42/", " " + base + "42/checks?x=1#y ", base + "42/files"} {
		repo, number, err := parsePullRequestURL(link)
		if err != nil || repo != "Owner/Repo" || number != 42 {
			t.Errorf("parse %q = %q, %d, %v", link, repo, number, err)
		}
	}
	for _, link := range []string{
		"http://github.com/Owner/Repo/pull/42", "https://github.com.other.test/Owner/Repo/pull/42",
		"https://name@github.com/Owner/Repo/pull/42", "https://github.com:443/Owner/Repo/pull/42",
		"https://github.com/Owner%2FRepo/pull/42", "https://github.com/Owner/../pull/42",
		"https://github.com/Owner/Repo/issues/42", base + "42/files/other", base + "42/../",
		base + "0", base + "+42", base + "042", base + "42.0", base + "99999999999999999999999999",
	} {
		if _, _, err := parsePullRequestURL(link); err == nil {
			t.Errorf("accepted %q", link)
		}
	}
}

func TestPreviewURLDefaultHostedOAuth(t *testing.T) {
	const prURL = "https://github.com/octo/fastapi/pull/42"
	const exact = "11111111-1111-4111-8111-111111111111"
	head := strings.Repeat("a", 40)
	f, _ := browserService(t, HTTPOptions{Hosted: true})
	parents := []api.AppResponse{
		{ID: "alpha-id", Slug: "alpha"}, {ID: "beta-id", Slug: "beta"},
		{ID: "stale-id", Slug: "stale"}, {ID: "private-id", Slug: "private-app"},
	}
	var duplicate, lookupFailed, replaceWhileReading, replaced atomic.Bool
	f.mu.Lock()
	f.apiHook = func(w http.ResponseWriter, r *http.Request, _ string) bool {
		path := r.URL.Path
		switch path {
		case "/v1/apps":
			_ = json.NewEncoder(w).Encode(parents)
			return true
		case "/v1/apps/stale":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: "private-id", Slug: "stale"})
			return true
		case "/v1/apps/private-app", "/v1/preview/pr-42-private-app", "/v1/preview/pr-42-stale":
			t.Errorf("lookup queried an unconsented identity: %s", path)
			http.NotFound(w, r)
			return true
		}
		for _, parent := range parents[:2] {
			slug := "pr-42-" + parent.Slug
			switch path {
			case "/v1/apps/" + parent.Slug:
				if parent.Slug == "alpha" && replaced.Load() {
					parent.ID = "alpha-recreated"
				}
				_ = json.NewEncoder(w).Encode(parent)
				return true
			case "/v1/preview/" + slug:
				_ = json.NewEncoder(w).Encode(api.PreviewResourceResponse{
					App:    api.AppResponse{ID: "root-" + parent.Slug, Slug: slug, PreviewOfSlug: parent.Slug, PreviewPRNumber: 42},
					Parent: &parent, LatestDeployment: &api.DeploymentResponse{ID: "stale-latest"},
				})
				return true
			case "/v1/preview/" + slug + "/environment":
				if parent.Slug == "beta" && lookupFailed.Load() {
					api.WriteProblem(w, api.ErrCapacity("internal-only-backend-detail"))
					return true
				}
				repo := "octo/fastapi"
				if parent.Slug == "beta" && !duplicate.Load() {
					repo = "different/fastapi"
				}
				_ = json.NewEncoder(w).Encode(api.PreviewEnvironmentStatusResponse{
					RootSlug: slug, RepoFullName: repo, PRNumber: 42, CommitSHA: head, Phase: "failed",
					Members: []api.PreviewEnvironmentMemberResponse{{AppID: "root-" + parent.Slug, Slug: slug, DeploymentID: exact, DeploymentStatus: "failed"}},
					Diagnosis: &api.PreviewEnvironmentDiagnosis{
						CommitSHA: head, Phase: "failed", VerificationStatus: "pending", NextAction: "Inspect the failed build.",
						Failure: &api.PreviewEnvironmentFailure{Stage: "image_build", CommitSHA: head, DeploymentID: exact, ParentApp: parent.Slug},
					},
				})
				if parent.Slug == "alpha" && replaceWhileReading.Load() {
					replaced.Store(true)
				}
				return true
			}
		}
		return false
	}
	f.mu.Unlock()

	flow := f.begin(scopeRead)
	form := url.Values{"request_id": {flow.requestID}, "csrf": {flow.csrf}, "decision": {"start-login"}, "access": {"inspect"}, "toolsets": {""}}
	start := f.submitConsent(flow, form, f.server.URL)
	if page := readPage(t, start); start.StatusCode != http.StatusSeeOther {
		t.Fatalf("start hosted read-only connection = %d %s", start.StatusCode, page)
	}
	back, err := flow.client.Get(f.server.URL + "/mcp/oauth/continue")
	if err != nil {
		t.Fatal(err)
	}
	page := readPage(t, back)
	if back.StatusCode != http.StatusOK {
		t.Fatalf("continue hosted read-only connection = %d %s", back.StatusCode, page)
	}
	form.Del("csrf")
	for _, match := range hiddenInput.FindAllStringSubmatch(page, -1) {
		if match[1] == "csrf" {
			form.Set("csrf", match[2])
		}
	}
	form.Set("decision", "approve")
	form.Set("app_access", "selected")
	form["apps"] = []string{"alpha", "beta", "stale"}
	approved := f.submitConsent(flow, form, f.server.URL)
	if page := readPage(t, approved); approved.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve hosted read-only connection = %d %s", approved.StatusCode, page)
	}
	redirect, err := url.Parse(approved.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	var tokens tokenResponse
	decodeResponse(t, f.exchange(redirect.Query().Get("code"), testVerifier, f.resource, f.clientID), &tokens) //nolint:bodyclose // decodeResponse closes the response body.
	if tokens.Scope != scopeRead || tokens.AccessToken == "" {
		t.Fatal("expected a fresh inspect-only token")
	}
	client, ctx := f.connect(tokens, "2026-07-28")
	args := previewArgs{PullRequestURL: prURL}
	read := func(args previewArgs, parent string) {
		t.Helper()
		fields := callTool(t, ctx, client, previewReviewTool, args, false)
		var review previewReview
		if err := json.Unmarshal(fields["preview_review"], &review); err != nil {
			t.Fatal(err)
		}
		if review.ParentApp != parent || review.CommitSHA != head || review.DeploymentID != exact ||
			review.FailureStage != "image_build" || review.NextAction != "Inspect the failed build." || fields["latest_deployment"] != nil {
			t.Fatalf("incorrect exact-PR result: %+v", review)
		}
	}
	problem := func(args previewArgs, code string) string {
		t.Helper()
		fields := callTool(t, ctx, client, previewReviewTool, args, true)
		var got, message string
		_ = json.Unmarshal(fields["code"], &got)
		_ = json.Unmarshal(fields["message"], &message)
		if got != code || fields["preview_review"] != nil || strings.Contains(message, head) || strings.Contains(message, exact) ||
			strings.Contains(message, "private-app") || strings.Contains(message, "stale") || strings.Contains(message, "internal-only-backend-detail") {
			t.Fatalf("unexpected error: %s %s", got, message)
		}
		return message
	}
	read(args, "alpha")
	problem(previewArgs{PullRequestURL: "https://github.com/private/fastapi/pull/42"}, "preview_environment_not_found")
	problem(previewArgs{App: "beta", PullRequestURL: prURL}, "preview_environment_not_found")
	problem(previewArgs{PRNumber: 42, PullRequestURL: prURL}, "invalid_argument")
	lookupFailed.Store(true)
	problem(args, "preview_lookup_unavailable")
	lookupFailed.Store(false)
	duplicate.Store(true)
	if message := problem(args, "preview_parent_ambiguous"); !strings.Contains(message, "alpha, beta") {
		t.Fatalf("missing sorted consented choices: %s", message)
	}
	read(previewArgs{App: "beta", PullRequestURL: prURL}, "beta")
	duplicate.Store(false)
	replaceWhileReading.Store(true)
	problem(args, "preview_environment_not_found")
}
