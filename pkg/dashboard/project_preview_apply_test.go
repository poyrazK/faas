package dashboard_test

import (
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/dashboard"
	"github.com/onebox-faas/faas/pkg/dashboard/views"
)

func TestRenderProjectPreview_ShowsDeploymentProblems(t *testing.T) {
	page := dashboard.Page{
		Title: "Affected workloads preview",
		Body:  "project_preview",
		Data: views.ProjectPreviewView{ProjectSlug: "demo", Preview: true,
			ApplyResult: &views.ProjectPreviewApplyResult{
				DeploymentProblems: []views.ProjectPreviewDeploymentProblem{
					{Slug: "api", Detail: "deploy rate limit reached"},
					{Slug: "web", Detail: "source checkpoint failed", Accepted: true},
				},
			},
		},
	}
	rec := httptest.NewRecorder()
	if err := dashboard.Render(rec, slog.Default(), "", page); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	for _, want := range []string{"Apply recorded with deployment problems", "deployment not accepted", "deploy rate limit reached", "deployment accepted with a warning", "source checkpoint failed"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(body, "Apply complete at") {
		t.Error("partial apply must not report a clean completion")
	}
}

func TestRenderProjectPreview_ShowsPathRouteRemovalBeforeApply(t *testing.T) {
	page := dashboard.Page{
		Title: "Affected workloads preview",
		Body:  "project_preview",
		Data: views.ProjectPreviewView{ProjectSlug: "demo", Preview: true, CanApply: true,
			ConfigurationNotes: []views.ProjectPreviewConfigurationNote{
				{Text: "routes: [] clears manifest-owned routes on selected project workloads"},
				{Slug: "web", Text: "web: manifest-owned path rule removals"},
			},
		},
	}
	rec := httptest.NewRecorder()
	if err := dashboard.Render(rec, slog.Default(), "", page); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"clears manifest-owned routes", "web: manifest-owned path rule removals", "Exclude web"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
}
