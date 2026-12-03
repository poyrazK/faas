package state_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectReleaseGatewayEditsExcludeWeightedFallbackPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "gateway-edits@example.com", api.PlanPro)
	check(err)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "gateway-edits"})
	check(err)
	env, err := store.ProjectEnvironmentBySlug(ctx, account.ID, project.ID, "production")
	check(err)
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID, Slug: "gateway-edits",
		Status: state.AppActive, Manifest: state.AppManifest{RevisionPinTTLSeconds: 3600}})
	check(err)
	deployment := func(dark bool) state.ProjectReleaseMember {
		t.Helper()
		dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
			Scope: env.Slug, ImageDigest: "sha256:" + uuid.NewString(), TrafficPercentExplicit: dark})
		check(err)
		check(store.SetDeploymentRootfs(ctx, dep.ID, "/test/rootfs", "test/"+dep.ID, 4096))
		if dark {
			check(store.MarkDeploymentLiveDark(ctx, dep.ID))
		} else {
			check(store.MarkDeploymentLive(ctx, dep.ID))
		}
		return state.ProjectReleaseMember{AppID: app.ID, DeploymentID: dep.ID}
	}
	fallback := []state.ProjectReleaseMember{deployment(false)}
	members := []state.ProjectReleaseMember{deployment(true)}
	first, err := store.PublishProjectReleaseSetIfActive(ctx, account.ID, project.ID, env.Slug, "", fallback, 1800, members)
	check(err)

	insertEdit := func() int64 {
		t.Helper()
		var id int64
		check(pool.QueryRow(ctx, `
			INSERT INTO edge_rule_change_log (app_id, rule_id, operation, created_at)
			VALUES ($1, $2, 'updated', clock_timestamp()) RETURNING id`,
			app.ID, uuid.NewString()).Scan(&id))
		return id
	}
	serving := insertEdit()
	check(store.DeactivateProjectReleaseSetIfActive(ctx, account.ID, project.ID, env.Slug, first.ID, fallback))
	duringFallback := insertEdit()
	_, err = store.PublishProjectReleaseSetIfActive(ctx, account.ID, project.ID, env.Slug, "", fallback, 1800, members)
	check(err)
	activations, err := store.ListProjectReleaseActivationEvents(ctx, account.ID, project.ID, env.Slug, cursor.Key{}, 2)
	check(err)
	if len(activations) != 2 {
		t.Fatalf("activations = %+v, want two activations", activations)
	}
	edits, err := store.ListProjectReleaseGatewayEdits(ctx, state.ProjectReleaseGatewayEditQuery{
		AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID, AppIDs: []string{app.ID},
		Baseline: activations[1], Target: activations[0],
	})
	check(err)
	if len(edits) != 1 || edits[0].ID != serving {
		t.Fatalf("edits = %+v, want serving edit %d and omit fallback edit %d", edits, serving, duringFallback)
	}
}
