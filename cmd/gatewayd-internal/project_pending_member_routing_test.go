package main

// adr: 20261219113705

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// An app added to a released project keeps its host and its own weighted
// deployment until a release includes it, and again after a rollback to a
// release from before it joined.
func TestPendingProjectMemberRoutingPostgres(t *testing.T) {
	for _, scope := range []string{"production", state.DefaultEnvScope} {
		t.Run(scope, func(t *testing.T) {
			f := newPublicRoutingPGFixture(t)
			core := f.deployment(t, "production", "sha256:core")
			f.publish(t, core.ID)

			// The same fixture helpers act on the added app.
			added := f
			app, err := f.store.CreateApp(t.Context(), state.App{AccountID: f.app.AccountID, OrgID: f.project.OrgID, Slug: "added-app",
				Type: state.AppTypeApp, RAMMB: 128, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
			if err != nil {
				t.Fatal(err)
			}
			added.app = app
			own := added.deployment(t, scope, "sha256:own")
			moved, err := f.store.AddAppToProject(state.WithManagedProjectAdditions(t.Context()), state.ProjectAppAddition{AccountID: f.app.AccountID, OrgID: f.project.OrgID, ProjectID: f.project.ID, AppID: added.app.ID})
			if err != nil {
				t.Fatal(err)
			}
			added.app = moved
			environment, err := f.store.ProjectEnvironmentBySlug(t.Context(), f.app.AccountID, f.project.ID, "production")
			if err != nil {
				t.Fatal(err)
			}
			router := pgRouter{store: f.store, appsSuffix: ".apps.gregale.dev", tenantSurfacesEnabled: func() bool { return false }}
			inputs := gateway.PublicRoutingInputs{Valid: true, Scope: "production", ResolveRelease: true}
			wantServing := func(when, id string, released bool) {
				t.Helper()
				snapshot := assertViewMatchesExact(t, added, added.routingApp(), inputs)
				if (snapshot.ReleaseID != "") != released {
					t.Fatalf("%s: release %q, want one: %v", when, snapshot.ReleaseID, released)
				}
				if released && snapshot.ReleaseDeploymentID != id {
					t.Fatalf("%s: release deployment %q, want %q", when, snapshot.ReleaseDeploymentID, id)
				}
				if !released && (len(snapshot.Weights) != 1 || snapshot.Weights[0].ID != id) {
					t.Fatalf("%s: weights %+v, want %q", when, snapshot.Weights, id)
				}
				got, found, err := router.environmentDeployment(t.Context(), added.app, environment)
				if err != nil || !found || got.ID != id {
					t.Fatalf("%s: production environment serves %q %v %v, want %q", when, got.ID, found, err, id)
				}
			}
			wantServing("pending", own.ID, false)

			next := added.deployment(t, "production", "sha256:next")
			member := []state.ProjectReleaseMember{{AppID: f.app.ID, DeploymentID: core.ID}, {AppID: added.app.ID, DeploymentID: next.ID}}
			if _, err := f.store.PublishProjectReleaseSet(t.Context(), f.app.AccountID, f.project.ID, "production", 1800, member); err != nil {
				t.Fatal(err)
			}
			wantServing("released", next.ID, true)

			f.publish(t, core.ID)
			wantServing("rolled back", next.ID, false)
		})
	}
}
