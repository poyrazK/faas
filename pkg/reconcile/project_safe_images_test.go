package reconcile

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectSafePinnedImageAdmission(t *testing.T) {
	base := reposcan.Workload{Name: "web", RootDir: "web", Class: reposcan.ClassHTTP,
		Tier: reposcan.TierCompose, Image: "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)}
	app := workloadToDraftApp(state.Project{}, base, "", api.PlanPro, workloadNameSet([]reposcan.Workload{base}))
	newImage := "ghcr.io/acme/web@sha256:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name string
		edit func(*reposcan.Workload, *state.App)
		ok   bool
	}{
		{"pinned", func(_ *reposcan.Workload, _ *state.App) {}, true},
		{"tag", func(w *reposcan.Workload, _ *state.App) { w.Image = "ghcr.io/acme/web:latest" }, false},
		{"different repository", func(w *reposcan.Workload, _ *state.App) {
			w.Image = "ghcr.io/acme/other@sha256:" + strings.Repeat("b", 64)
		}, false},
		{"different command", func(w *reposcan.Workload, _ *state.App) { w.Command = []string{"new-command"} }, false},
		{"different port", func(w *reposcan.Workload, _ *state.App) { w.Ports = []int{8080} }, false},
		{"source switched to image", func(_ *reposcan.Workload, a *state.App) { a.Manifest.ProjectImage = "" }, false},
		{"worker", func(_ *reposcan.Workload, a *state.App) { a.Manifest.ExecutionMode = api.ExecutionModeWorker }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, a := base, app
			w.Image = newImage
			tc.edit(&w, &a)
			got, err := ProjectSafeReleaseApps([]state.App{a}, reposcan.Result{Workloads: []reposcan.Workload{w}}, false, false)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v", err)
			}
			if tc.ok {
				if len(got) != 1 || got[0].Manifest.ProjectImage != base.Image {
					t.Fatalf("selection changed the serving configuration: %+v", got)
				}
				image, err := PinnedProjectReleaseImage(got[0], w, []reposcan.Workload{w})
				if err != nil || image != newImage {
					t.Fatalf("candidate digest=%q %v", image, err)
				}
			}
		})
	}
}
