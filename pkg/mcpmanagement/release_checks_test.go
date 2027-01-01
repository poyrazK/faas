package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// releaseChecksBackend serves release r2 after r1 of app checkout, a release
// of another app, and the four reads.
func releaseChecksBackend(t *testing.T) *httptest.Server {
	t.Helper()
	changed := 12.5
	commits := make([]api.ReleaseNotesCommit, releaseNotesMaxItems+1)
	for i := range commits {
		commits[i] = api.ReleaseNotesCommit{SHA: "abc", Subject: "Change", URL: "https://github.com/acme/shop/commit/abc"}
	}
	report := func(app string) api.ReleaseReport {
		return api.ReleaseReport{App: app, Days: 7, Current: api.ReleaseReportPeriod{Releases: 3, Failed: 1}, Apps: []api.ReleaseReportApp{}}
	}
	answers := map[string]any{
		"/v1/apps/checkout":        api.AppResponse{ID: "app-one", Slug: "checkout"},
		"/v1/apps/other":           api.AppResponse{ID: "app-two", Slug: "other"},
		"/v1/deployments/r2":       api.DeploymentResponse{ID: "r2", AppID: "app-one", Scope: "default"},
		"/v1/deployments/r1":       api.DeploymentResponse{ID: "r1", AppID: "app-one", Scope: "default"},
		"/v1/deployments/staging1": api.DeploymentResponse{ID: "staging1", AppID: "app-one", Scope: "staging"},
		"/v1/deployments/foreign":  api.DeploymentResponse{ID: "foreign", AppID: "app-two", Scope: "default"},
		"/v1/deployments/r2/migration-check": api.MigrationCheck{DeploymentID: "r2", Status: "risky", Migrations: 2, NewMigrations: []string{"2.sql"}, Unread: []string{},
			Risks: []api.MigrationRisk{{Code: api.MigrationRiskColumnDropped, Effect: api.MigrationRiskBreaksServing, Path: "2.sql", Line: 3, NextAction: "later"}}},
		"/v1/deployments/r1/migration-check": api.MigrationCheck{DeploymentID: "r2"},
		"/v1/deployments/r2/visual-check": api.VisualCheck{DeploymentID: "r2", App: "checkout", State: api.VisualCheckChanged, Holding: true,
			Pages: []api.VisualCheckPage{{Path: "/", State: api.VisualCheckUnchanged, Pictures: []string{"after"}},
				{Path: "/pricing", State: api.VisualCheckChanged, ChangedPercent: &changed, Pictures: []string{"before", "after", "difference"}}}},
		"/v1/deployments/r2/release-notes": api.ReleaseNotes{App: "checkout", CommitsKnown: true, TotalCommits: len(commits), Commits: commits,
			PullRequests: []api.ReleaseNotesPullRequest{{Number: 7, Title: "Faster " + testToken, URL: "https://github.com/acme/shop/pull/7"}},
			Changes:      releaseDiffFixture("checkout", "r2", "r1")},
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		switch r.URL.Path {
		case "/v1/deployments/r2/visual-check/pages/2/difference":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
			return
		case "/v1/release-report":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(report(r.URL.Query().Get("app")))
			return
		}
		answer, ok := answers[r.URL.Path]
		if !ok {
			t.Errorf("unexpected read %s", r.URL)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(backend.Close)
	return backend
}

func TestReleaseChecks(t *testing.T) {
	backend := releaseChecksBackend(t)
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}}, "2026-07-28")

	migration := callTool(t, ctx, cs, migrationCheckTool, migrationCheckArgs{DeploymentID: "r2"}, false)
	if got := string(migration["risks"]); !strings.Contains(got, api.MigrationRiskColumnDropped) || !strings.Contains(got, "next_action") {
		t.Errorf("migration risks = %s", got)
	}
	visual := callTool(t, ctx, cs, visualCheckTool, visualCheckArgs{DeploymentID: "r2"}, false)
	if string(visual["person_must_accept"]) != "true" {
		t.Errorf("person_must_accept = %s", visual["person_must_accept"])
	}
	var pages []visualCheckPageView
	if err := json.Unmarshal(visual["pages"], &pages); err != nil || len(pages) != 2 || pages[1].Page != 2 || pages[0].Next != nil ||
		pages[1].Next == nil || pages[1].Next.Arguments["picture"] != "difference" {
		t.Errorf("pages = %s, %v", visual["pages"], err)
	}
	notes := callTool(t, ctx, cs, releaseNotesTool, releaseNotesArgs{DeploymentID: "r2", Against: "r1"}, false)
	if string(notes["against"]) != `"r1"` || string(notes["details_truncated"]) != "true" || string(notes["total_commits"]) != "51" {
		t.Errorf("notes = %s", mustJSON(t, notes))
	}
	if report := callTool(t, ctx, cs, releaseReportTool, releaseReportArgs{Days: 7}, false); !strings.Contains(string(report["current"]), `"failed":1`) {
		t.Errorf("report = %s", mustJSON(t, report))
	}
}

func TestVisualCheckAnswersWithPicture(t *testing.T) {
	backend := releaseChecksBackend(t)
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}}, "2026-07-28")
	result, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: visualCheckTool, Arguments: visualCheckArgs{DeploymentID: "r2", Page: 2, Picture: "difference"}})
	if err != nil || result.IsError || len(result.Content) != 2 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if image, ok := result.Content[1].(*mcp.ImageContent); !ok || string(image.Data) != "jpeg" || image.MIMEType != "image/jpeg" {
		t.Errorf("image = %+v", result.Content[1])
	}
}

func TestReleaseChecksRefuse(t *testing.T) {
	backend := releaseChecksBackend(t)
	all := Options{APIBase: backend.URL, Toolsets: []string{ToolsetRelease}}
	selected := all
	selected.AllowedApps = map[string]string{"checkout": "app-one"}
	for _, tc := range []struct {
		name, tool string
		opts       Options
		args       any
		code       string
	}{
		{"wrong check", migrationCheckTool, all, migrationCheckArgs{DeploymentID: "r1"}, "invalid_response"},
		{"page without picture", visualCheckTool, all, visualCheckArgs{DeploymentID: "r2", Page: 1}, "invalid_argument"},
		{"unknown picture", visualCheckTool, all, visualCheckArgs{DeploymentID: "r2", Page: 1, Picture: "../x"}, "invalid_argument"},
		{"picture not kept", visualCheckTool, all, visualCheckArgs{DeploymentID: "r2", Page: 1, Picture: "difference"}, "visual_picture_not_kept"},
		{"page past the end", visualCheckTool, all, visualCheckArgs{DeploymentID: "r2", Page: 3, Picture: "after"}, "visual_picture_not_kept"},
		{"against another app", releaseNotesTool, all, releaseNotesArgs{DeploymentID: "r2", Against: "foreign"}, "invalid_argument"},
		{"against another environment", releaseNotesTool, all, releaseNotesArgs{DeploymentID: "r2", Against: "staging1"}, "invalid_argument"},
		{"days", releaseReportTool, all, releaseReportArgs{Days: 91}, "invalid_argument"},
		{"migration outside consent", migrationCheckTool, selected, migrationCheckArgs{DeploymentID: "foreign"}, "app_access_denied"},
		{"visual outside consent", visualCheckTool, selected, visualCheckArgs{DeploymentID: "foreign"}, "app_access_denied"},
		{"notes outside consent", releaseNotesTool, selected, releaseNotesArgs{DeploymentID: "foreign"}, "app_access_denied"},
		{"against outside consent", releaseNotesTool, selected, releaseNotesArgs{DeploymentID: "r2", Against: "foreign"}, "app_access_denied"},
		{"account report with selected apps", releaseReportTool, selected, releaseReportArgs{}, "app_required"},
		{"report outside consent", releaseReportTool, selected, releaseReportArgs{App: "other"}, "app_access_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs, ctx := connectSelectedTestServer(t, backend, tc.opts, "2026-07-28")
			view := callTool(t, ctx, cs, tc.tool, tc.args, true)
			if got := string(view["code"]); got != `"`+tc.code+`"` {
				t.Errorf("code = %s, want %s", got, tc.code)
			}
		})
	}
}
