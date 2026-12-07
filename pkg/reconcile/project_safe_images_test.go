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
			got, err := ProjectSafeReleaseApps([]state.App{a}, reposcan.Result{Workloads: []reposcan.Workload{w}}, false, false, ProjectReleaseSources{})
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v", err)
			}
			if tc.ok {
				if len(got) != 1 || got[0].Manifest.ProjectImage != base.Image {
					t.Fatalf("selection changed the serving configuration: %+v", got)
				}
				image, err := PinnedProjectReleaseImage(got[0], w, []reposcan.Workload{w}, ProjectReleaseSources{}, false, false)
				if err != nil || image != newImage {
					t.Fatalf("candidate digest=%q %v", image, err)
				}
			}
		})
	}
}

// Datastores ride along in an atomic release only when the caller verified
// they stay as they are (ADR-20261019120004 amendment 2).
func TestProjectSafeReleaseDatastores(t *testing.T) {
	source := reposcan.Workload{Name: "api", RootDir: "api", Class: reposcan.ClassHTTP, SourceSHA256: "new", Tier: reposcan.TierCompose}
	image := reposcan.Workload{Name: "web", RootDir: "web", Class: reposcan.ClassHTTP, Tier: reposcan.TierCompose, Image: "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)}
	db := []reposcan.Managed{{Name: "db", Kind: "postgres"}}
	for name, workloads := range map[string][]reposcan.Workload{"source": {source}, "mixed": {source, image}} {
		t.Run(name, func(t *testing.T) {
			names := workloadNameSet(workloads)
			apps := make([]state.App, 0, len(workloads))
			for _, w := range workloads {
				apps = append(apps, workloadToDraftApp(state.Project{}, w, "", api.PlanPro, names))
			}
			apps[0].Manifest.ProjectSourceSHA256 = "old"
			scan := reposcan.Result{Workloads: workloads, Managed: db}
			if _, err := ProjectSafeReleaseApps(apps, scan, false, false, ProjectReleaseSources{}); err == nil {
				t.Fatal("unverified datastores were admitted")
			}
			got, err := ProjectSafeReleaseApps(apps, scan, false, false, ProjectReleaseSources{DatastoresVerified: true})
			if err != nil || len(got) != len(workloads) {
				t.Fatalf("verified datastores = %d apps, %v", len(got), err)
			}
		})
	}
}

// A tag deploys the digest the CLI pinned it to; the pin must name the
// tag's own repository, and a digest reference needs none
// (ADR-20261019120004 amendment 1).
func TestProjectSafeImageTagPins(t *testing.T) {
	base := reposcan.Workload{Name: "Web", RootDir: "web", Class: reposcan.ClassHTTP,
		Tier: reposcan.TierCompose, Image: "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)}
	app := workloadToDraftApp(state.Project{}, base, "", api.PlanPro, workloadNameSet([]reposcan.Workload{base}))
	pin := "ghcr.io/acme/web@sha256:" + strings.Repeat("c", 64)
	tagged := func(image, digest string) map[string]api.ProjectImagePin {
		return map[string]api.ProjectImagePin{"web": {Image: image, Digest: digest}}
	}
	for _, tc := range []struct {
		name  string
		image string
		pins  map[string]api.ProjectImagePin
		want  string
	}{
		{"tag with pin", "ghcr.io/acme/web:1.4", tagged("ghcr.io/acme/web:1.4", pin), pin},
		{"tag without pin", "ghcr.io/acme/web:1.4", nil, ""},
		{"pin from another tag", "ghcr.io/acme/web:1.4", tagged("ghcr.io/acme/web:2.0", pin), ""},
		{"pin in another repository", "ghcr.io/acme/web:1.4", tagged("ghcr.io/acme/web:1.4", "ghcr.io/acme/other@sha256:"+strings.Repeat("c", 64)), ""},
		{"pin is a tag", "ghcr.io/acme/web:1.4", tagged("ghcr.io/acme/web:1.4", "ghcr.io/acme/web:1.5"), ""},
		{"tag in another repository", "ghcr.io/acme/other:1.4", tagged("ghcr.io/acme/other:1.4", "ghcr.io/acme/other@sha256:"+strings.Repeat("c", 64)), ""},
		{"digest with a different pin", pin, tagged(pin, "ghcr.io/acme/web@sha256:"+strings.Repeat("d", 64)), ""},
		{"pin for an unknown workload", pin, map[string]api.ProjectImagePin{"api": {Image: pin, Digest: pin}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := base
			w.Image = tc.image
			scan := reposcan.Result{Workloads: []reposcan.Workload{w}}
			sources := NewProjectReleaseSources(nil, tc.pins)
			_, err := ProjectSafeReleaseApps([]state.App{app}, scan, false, false, sources)
			if (err == nil) != (tc.want != "") {
				t.Fatalf("err = %v", err)
			}
			if tc.want == "" {
				return
			}
			if got, err := PinnedProjectReleaseImage(app, w, scan.Workloads, sources, false, false); err != nil || got != tc.want {
				t.Fatalf("candidate = %q %v, want %q", got, err, tc.want)
			}
		})
	}
}

// One release mixes a source workload, a registry image, a local upload, a
// worker and a migration; each is checked by where its artifact comes from.
func TestProjectSafeMixedRelease(t *testing.T) {
	digest := "ghcr.io/acme/web@sha256:" + strings.Repeat("a", 64)
	source := reposcan.Workload{Name: "api", RootDir: "api", Class: reposcan.ClassHTTP, SourceSHA256: "new", Tier: reposcan.TierCompose}
	image := reposcan.Workload{Name: "web", RootDir: "web", Class: reposcan.ClassHTTP, Tier: reposcan.TierCompose, Image: digest}
	local := reposcan.Workload{Name: "admin", RootDir: "admin", Class: reposcan.ClassHTTP, Tier: reposcan.TierCompose, Image: "admin:dev"}
	all := []reposcan.Workload{source, image, local}
	names := workloadNameSet(all)
	apps := []state.App{
		workloadToDraftApp(state.Project{}, source, "", api.PlanPro, names),
		workloadToDraftApp(state.Project{}, image, "", api.PlanPro, names),
		workloadToDraftApp(state.Project{}, local, "", api.PlanPro, names),
	}
	apps[0].Manifest.ProjectSourceSHA256 = "old"
	apps[2].Manifest.ProjectImage = "admin:previous"
	next := image
	next.Image = "ghcr.io/acme/web@sha256:" + strings.Repeat("b", 64)
	nextLocal := local
	nextLocal.Image = "admin:next"
	scan := reposcan.Result{Workloads: []reposcan.Workload{source, next, nextLocal}}
	sources := NewProjectReleaseSources([]string{"admin"}, nil)

	if got, err := ProjectSafeReleaseApps(apps, scan, false, false, sources); err != nil || len(got) != 3 {
		t.Fatalf("mixed release = %d apps, %v", len(got), err)
	}
	if got, err := PinnedProjectReleaseImage(apps[2], nextLocal, scan.Workloads, sources, false, false); err != nil || got != "" {
		t.Fatalf("local image candidate = %q %v, want the upload", got, err)
	}
	if _, err := ProjectSafeReleaseApps(apps, scan, false, false, ProjectReleaseSources{}); err == nil {
		t.Fatal("a local tag without its upload was admitted as a registry image")
	}
	pinnedLocal := NewProjectReleaseSources([]string{"admin"}, map[string]api.ProjectImagePin{"admin": {Image: "admin:next", Digest: digest}})
	if _, err := ProjectSafeReleaseApps(apps, scan, false, false, pinnedLocal); err == nil {
		t.Fatal("a pin on an uploaded image was admitted and would be ignored")
	}
	twice := scan
	twice.Workloads = []reposcan.Workload{source, next, nextLocal, {Name: "WEB", RootDir: "other", Class: reposcan.ClassHTTP, Tier: reposcan.TierCompose, Image: digest}}
	if _, err := ProjectSafeReleaseApps(append(apps, apps[1]), twice, false, false, sources); err == nil {
		t.Fatal("two image workloads with one name were admitted")
	}

	t.Run("image release command needs --migrate", func(t *testing.T) {
		migrating := scan
		migrating.Workloads = []reposcan.Workload{source, next, nextLocal}
		migrating.Workloads[1].ReleaseCommand = []string{"./migrate"}
		if _, err := ProjectSafeReleaseApps(apps, migrating, false, false, sources); err == nil {
			t.Fatal("an image release command was admitted without --migrate")
		}
		if _, err := ProjectSafeReleaseApps(apps, migrating, true, false, sources); err != nil {
			t.Fatalf("--migrate refused an image release command: %v", err)
		}
	})
	t.Run("image worker needs --workers", func(t *testing.T) {
		workers := append([]state.App(nil), apps...)
		workers[1].Manifest.ExecutionMode = api.ExecutionModeWorker
		if _, err := ProjectSafeReleaseApps(workers, scan, false, false, sources); err == nil {
			t.Fatal("an image worker was admitted without --workers")
		}
		if _, err := ProjectSafeReleaseApps(workers, scan, false, true, sources); err != nil {
			t.Fatalf("--workers refused an image worker: %v", err)
		}
	})
	t.Run("source workload still cannot change configuration", func(t *testing.T) {
		changed := scan
		changed.Workloads = []reposcan.Workload{source, next, nextLocal}
		changed.Workloads[0].Command = []string{"new-command"}
		if _, err := ProjectSafeReleaseApps(apps, changed, false, false, sources); err == nil {
			t.Fatal("a mixed release changed a source workload's command")
		}
	})
}
