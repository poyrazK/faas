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
	second, err := store.PublishProjectReleaseSetIfActive(ctx, account.ID, project.ID, env.Slug, "", fallback, 1800, members)
	check(err)
	activations, err := store.ListProjectReleaseActivationEvents(ctx, account.ID, project.ID, env.Slug, cursor.Key{}, 2)
	check(err)
	if len(activations) != 2 {
		t.Fatalf("activations = %+v, want two activations", activations)
	}
	query := state.ProjectReleaseGatewayEditQuery{
		AccountID: account.ID, ProjectID: project.ID, EnvironmentID: env.ID, AppIDs: []string{app.ID},
		Baseline: activations[1], Target: activations[0],
	}
	history, err := store.ListProjectReleaseGatewayEdits(ctx, query)
	check(err)
	if history.Coverage != api.ProjectReleaseImpactComplete || len(history.Edits) != 1 || history.Edits[0].ID != serving {
		t.Fatalf("history = %+v, want complete coverage with serving edit %d and omit fallback edit %d", history, serving, duringFallback)
	}

	// Seed a historical workload that is absent from both endpoints and
	// can no longer be read. Use the active release to retain the fixture
	// through the activation finalization trigger.
	middle := query.Baseline.RecordedAt.Add(query.Target.RecordedAt.Sub(query.Baseline.RecordedAt) / 2)
	_, err = pool.Exec(ctx, `
		INSERT INTO project_release_activation_events
			(activation_id, environment_id, release_id, recorded_at, before_members, after_members)
		VALUES ($1, $2, $3, $4, '[]'::jsonb,
			jsonb_build_array(jsonb_build_object('app_id', $5::uuid), jsonb_build_object('app_id', $6::uuid)))`,
		uuid.NewString(), env.ID, second.ID, middle, app.ID, uuid.NewString())
	check(err)
	history, err = store.ListProjectReleaseGatewayEdits(ctx, query)
	check(err)
	if history.Coverage != api.ProjectReleaseImpactPartial {
		t.Fatalf("history = %+v, want partial coverage for the omitted intermediate workload", history)
	}
	query.AppIDs = nil
	history, err = store.ListProjectReleaseGatewayEdits(ctx, query)
	check(err)
	if history.Coverage != api.ProjectReleaseImpactUnavailable || len(history.Edits) != 0 {
		t.Fatalf("history without authorized workloads = %+v", history)
	}
}
