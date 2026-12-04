//go:build !no_pg

package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProductionProjectPreviewBatchPG(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "preview-batch@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	makeProject := func(slug string) state.Project {
		t.Helper()
		project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: slug})
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	makeApp := func(project state.Project, slug string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: slug, WorkloadName: slug})
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	project := makeProject("preview")
	app := makeApp(project, "preview-api")
	other := makeApp(makeProject("other-project"), "other-api")
	live, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: state.DefaultEnvScope, Kind: state.DeploymentKindImage})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, live.ID, state.DeployLive, ""); err != nil {
		t.Fatal(err)
	}
	fail, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: state.DefaultEnvScope, Kind: state.DeploymentKindImage})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, fail.ID, state.DeployFailed, "fixture failure"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateCron(ctx, app.ID, "0 * * * *", "/tick", true); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO deployment_cron_activations(app_id,session_id,intent,fingerprint,revision,status) VALUES ($1::text::uuid,repeat('a',32),'{}',repeat('b',64),1,'prepared')`, app.ID); err != nil {
		t.Fatal(err)
	}
	read := func(crons bool) state.ProjectPreviewState {
		t.Helper()
		rows, err := store.ReadProductionProjectPreview(ctx, project.ID, []string{app.ID, other.ID}, crons)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := rows[app.ID]
		if !ok || len(rows) != 1 {
			t.Fatalf("wrong project scope: %+v", rows)
		}
		if got.LiveID != live.ID || got.LatestID != fail.ID || got.LatestStatus != state.DeployFailed || got.LatestScope != state.DefaultEnvScope {
			t.Fatalf("wrong live/latest deployments: %+v", got)
		}
		return got
	}
	if got := read(true); !got.HasHTTPCrons || !got.HasPreparedCron {
		t.Fatalf("missing cron data: %+v", got)
	}
	if got := read(false); got.HasHTTPCrons || got.HasPreparedCron {
		t.Fatalf("cron reads not suppressed: %+v", got)
	}
}
