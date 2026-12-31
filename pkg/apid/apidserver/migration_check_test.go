package apidserver_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261227090000
func TestMigrationCheckAPI(t *testing.T) {
	f := newScheduleFixture(t, "sql-app")
	srv, store, ctx := *f.e.S(), *f.e.Store(), context.Background()
	app, err := store.AppBySlug(ctx, "sql-app")
	if err != nil {
		t.Fatal(err)
	}
	d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: imageRef('a'), Status: state.DeployPending})
	if err != nil {
		t.Fatal(err)
	}
	path := "/v1/deployments/" + d.ID + "/migration-check"
	read := func(want int) (out api.MigrationCheck) {
		t.Helper()
		if rec := guardDo(t, f.e, http.MethodGet, path, nil, &out); rec.Code != want {
			t.Fatalf("GET = %d, want %d: %s", rec.Code, want, rec.Body)
		}
		return out
	}
	if err := srv.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	flag := capabilityFlag(t, "migration-check")
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: false})
	read(http.StatusNotFound)
	// The seeded app has no max_concurrency, which every update validates.
	block, bad, two := api.MigrationCheckPolicyBlock, "refuse", 2
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/sql-app", api.UpdateAppRequest{MigrationCheck: &block}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("setting with the preview off = %d %s", rec.Code, rec.Body)
	}
	srv.SeedPlatformFlag(flag, platformflags.Definition{Enabled: true, Default: true})
	if got := read(http.StatusOK); got.Status != api.MigrationCheckNotChecked || got.Note == "" || got.CheckedAt != nil || got.Risks == nil {
		t.Fatalf("unchecked = %+v", got)
	}
	if err := store.SaveDeploymentMigrationCheck(ctx, state.MigrationCheckRecord{DeploymentID: d.ID, Status: api.MigrationCheckRisky, Policy: "warn", Hashes: []string{"a", "b"},
		MigrationCheckFindings: state.MigrationCheckFindings{NewMigrations: []string{"migrations/2.sql"}, Risks: []api.MigrationRisk{{Code: api.MigrationRiskTableDropped,
			Effect: api.MigrationRiskBreaksServing, Path: "migrations/2.sql", Line: 1, Table: "users", NextAction: "x"}}}}); err != nil {
		t.Fatal(err)
	}
	if got := read(http.StatusOK); got.Status != api.MigrationCheckRisky || got.Migrations != 2 || len(got.Risks) != 1 || got.Note != "" || got.CheckedAt == nil || got.DeploymentID != d.ID {
		t.Fatalf("checked = %+v", got)
	}
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/sql-app", api.UpdateAppRequest{MigrationCheck: &bad, MaxConcurrency: &two}, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid setting = %d %s", rec.Code, rec.Body)
	}
	var updated api.AppResponse
	if rec := guardDo(t, f.e, http.MethodPatch, "/v1/apps/sql-app", api.UpdateAppRequest{MigrationCheck: &block, MaxConcurrency: &two}, &updated); rec.Code != http.StatusOK || updated.MigrationCheck != block {
		t.Fatalf("setting = %d %q: %s", rec.Code, updated.MigrationCheck, rec.Body)
	}
}
