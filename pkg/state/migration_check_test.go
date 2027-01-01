//go:build !no_pg

package state_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261227090000
func TestDeploymentMigrationChecks(t *testing.T) {
	pg, ctx, _ := pgWithPool(t)
	for name, s := range map[string]contractTestStore{"mem": state.NewMemStore(), "pg": pg} {
		t.Run(name, func(t *testing.T) {
			account, err := s.CreateAccount(ctx, "migrations-"+uuid.NewString()+"@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := s.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "migrations-" + uuid.NewString()[:8], Type: state.AppTypeApp,
				RAMMB: 128, MaxConcurrency: 1, IdleTimeoutS: 60, Manifest: state.AppManifest{MigrationCheck: api.MigrationCheckPolicyBlock}})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := s.AppByID(ctx, app.ID); err != nil || got.Manifest.MigrationCheck != api.MigrationCheckPolicyBlock {
				t.Fatalf("app setting = %+v, %v", got.Manifest, err)
			}
			var ids []string
			for _, digest := range []string{"sha256:a", "sha256:b", "sha256:c"} {
				d, err := s.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: digest,
					Status: state.DeployPending, Scope: "default"})
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, d.ID)
			}
			if _, err := s.DeploymentMigrationCheck(ctx, ids[0]); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("before any check: %v", err)
			}
			if err := s.SaveDeploymentMigrationCheck(ctx, state.MigrationCheckRecord{DeploymentID: ids[0], Status: api.MigrationCheckNoMigrations, Policy: "warn"}); err != nil {
				t.Fatal(err)
			}
			risky := state.MigrationCheckRecord{DeploymentID: ids[1], BaselineDeploymentID: ids[0], Status: api.MigrationCheckRisky, Policy: "block", Accepted: true,
				Hashes: []string{"aa", "bb"}, MigrationCheckFindings: state.MigrationCheckFindings{NewMigrations: []string{"migrations/2.sql"},
					Risks: []api.MigrationRisk{{Code: api.MigrationRiskColumnDropped, Table: "users", Column: "email", Path: "migrations/2.sql", Line: 3}}}}
			if err := s.SaveDeploymentMigrationCheck(ctx, risky); err != nil {
				t.Fatal(err)
			}
			replay := risky
			replay.Status, replay.MigrationCheckFindings = api.MigrationCheckClear, state.MigrationCheckFindings{}
			if err := s.SaveDeploymentMigrationCheck(ctx, replay); err != nil {
				t.Fatal(err)
			}
			if err := s.CopyDeploymentMigrationCheck(ctx, ids[1], ids[2]); err != nil {
				t.Fatal(err)
			}
			if err := s.CopyDeploymentMigrationCheck(ctx, uuid.NewString(), ids[2]); err != nil {
				t.Fatalf("copy of an unchecked original: %v", err)
			}
			for _, id := range ids[1:] {
				got, err := s.DeploymentMigrationCheck(ctx, id)
				if err != nil || got.DeploymentID != id || got.BaselineDeploymentID != ids[0] || got.Status != api.MigrationCheckRisky || !got.Accepted ||
					!slices.Equal(got.Hashes, risky.Hashes) || got.Migrations != 2 || !slices.Equal(got.Risks, risky.Risks) ||
					!slices.Equal(got.NewMigrations, risky.NewMigrations) || got.CreatedAt.IsZero() {
					t.Fatalf("check of %s = %+v, %v", id, got, err)
				}
			}
		})
	}
}
