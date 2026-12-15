//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// adr: 20261209221722 amendment 2 — a build-only deployment ends as built,
// never waits for imaging, pins as its service's image, and is collected once
// a newer one replaced it and no unfinished build reads it.
func TestBuildOnlyDeployment(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			s, web, _, _, _ := buildWaitFixture(t, backend, false)
			builtStore := s.(state.BuiltDeploymentStore)
			base, err := s.CreateApp(ctx, state.App{AccountID: web.AccountID, ProjectID: web.ProjectID, Slug: "built-base-" + backend, WorkloadName: "base", Type: state.AppTypeApp, WorkloadClass: state.WorkloadClassWorker})
			if err != nil {
				t.Fatal(err)
			}
			buildOnly := func() state.Deployment {
				t.Helper()
				dep, err := s.CreateDeployment(ctx, state.Deployment{AppID: base.ID, Kind: state.DeploymentKindDockerfile, Scope: "staging"})
				if err != nil {
					t.Fatal(err)
				}
				build, err := s.CreateBuild(ctx, dep.ID, state.DeploymentKindDockerfile, 0, "")
				if err != nil {
					t.Fatal(err)
				}
				claim, err := s.ClaimQueuedBuild(ctx, build.ID)
				if err != nil {
					t.Fatal(err)
				}
				prov := state.BuildProvenance{BuildID: claim.ID, StartedAt: claim.StartedAt, FinishedAt: time.Now(), BuildOnly: true}
				if err := s.CompleteBuild(ctx, claim, "/srv/build/"+dep.ID+".tar", storagekey.AppLayer(base.Slug, dep.ID), 10, prov); err != nil {
					t.Fatal(err)
				}
				got, err := s.DeploymentByID(ctx, dep.ID)
				if err != nil || got.Status != state.DeployBuilt || got.TrafficPercent != 0 {
					t.Fatalf("deployment = %s/%d, %v; want built with no traffic", got.Status, got.TrafficPercent, err)
				}
				return got
			}
			first := buildOnly()
			work, err := s.ListBuildsAwaitingImage(ctx, "", 10)
			if err != nil || len(work) != 0 {
				t.Fatalf("awaiting image = %+v, %v; a built deployment never images", work, err)
			}
			if latest, err := builtStore.LatestBuiltDeploymentForScope(ctx, base.ID, "staging"); err != nil || latest.ID != first.ID {
				t.Fatalf("latest built = %s, %v", latest.ID, err)
			}
			pin := state.DeploymentDependencyPin{Service: "base", AppID: base.ID, DeploymentID: first.ID, Kind: state.DependencyPinImage}
			reader, err := s.CreateDeployment(ctx, state.Deployment{AppID: web.ID, Kind: state.DeploymentKindDockerfile, Scope: "staging", BuildDependencies: []state.DeploymentDependencyPin{pin}})
			if err != nil {
				t.Fatal(err)
			}
			second := buildOnly()
			if latest, err := builtStore.LatestBuiltDeploymentForScope(ctx, base.ID, "staging"); err != nil || latest.ID != second.ID {
				t.Fatalf("latest built = %s, %v; want the newer one", latest.ID, err)
			}
			later := time.Now().Add(time.Hour)
			if replaced, err := builtStore.ListReplacedBuiltDeployments(ctx, later, 10); err != nil || len(replaced) != 0 {
				t.Fatalf("replaced = %+v, %v; a pending build still reads the first", replaced, err)
			}
			if _, err := s.SetDeploymentFailed(ctx, reader.ID, "test_failure", "test"); err != nil {
				t.Fatal(err)
			}
			if replaced, err := builtStore.ListReplacedBuiltDeployments(ctx, time.Now().Add(-time.Hour), 10); err != nil || len(replaced) != 0 {
				t.Fatalf("replaced = %+v, %v; the newer one is inside the grace", replaced, err)
			}
			replaced, err := builtStore.ListReplacedBuiltDeployments(ctx, later, 10)
			if err != nil || len(replaced) != 1 || replaced[0].DeploymentID != first.ID || replaced[0].AppSlug != base.Slug || replaced[0].RootfsKey != first.RootfsKey {
				t.Fatalf("replaced = %+v, %v; want the first", replaced, err)
			}
			if ok, err := builtStore.RetireBuiltDeployment(ctx, first.ID); !ok || err != nil {
				t.Fatalf("retire = %v, %v", ok, err)
			}
			if ok, err := builtStore.RetireBuiltDeployment(ctx, first.ID); ok || err != nil {
				t.Fatalf("second retire = %v, %v", ok, err)
			}
			if replaced, err := builtStore.ListReplacedBuiltDeployments(ctx, later, 10); err != nil || len(replaced) != 0 {
				t.Fatalf("replaced after retire = %+v, %v", replaced, err)
			}
		})
	}
}
