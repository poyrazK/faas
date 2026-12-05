package releasediff

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPostgresBindingDiffSeparatesDatabaseChangesFromCredentialRotation(t *testing.T) {
	primary := state.ReleasePostgresBinding{DatabaseID: "primary", DatabaseName: "orders-primary", Access: "read_write",
		BindingID: "old-binding", CredentialGeneration: 1}
	switched := state.ReleasePostgresBinding{DatabaseID: "next", DatabaseName: "orders-v2", Access: "read_only",
		BindingID: "new-binding", CredentialGeneration: 1}
	rotated := primary
	rotated.CredentialGeneration++
	from := state.ReleasePostgresBindings{"DATABASE_URL": primary, "REPORTS_URL": primary}
	to := state.ReleasePostgresBindings{"DATABASE_URL": switched, "REPORTS_URL": rotated}
	diff := postgresBindings(from, to)
	if !diff.FromKnown || !diff.ToKnown || len(diff.Items) != 2 {
		t.Fatalf("diff = %+v", diff)
	}
	database, credential := diff.Items[0], diff.Items[1]
	if database.Change != api.ReleaseDiffChanged || !database.DatabaseChanged || !database.AccessChanged || database.CredentialChange != "" ||
		database.From.DatabaseName != "orders-primary" || database.To.DatabaseName != "orders-v2" {
		t.Fatalf("database switch = %+v", database)
	}
	if credential.Change != api.ReleaseDiffChanged || credential.DatabaseChanged || credential.AccessChanged || credential.CredentialChange != "rotated" {
		t.Fatalf("credential rotation = %+v", credential)
	}
}

func TestReleaseDiffSummaryReportsUnknownPostgresCoverage(t *testing.T) {
	previous := state.Deployment{ID: "baseline", ImageDigest: "sha256:same", RuntimeBase: "node22"}
	target := previous
	target.ID = "target"
	observed := state.ReleasePostgresBindings{"DB": {DatabaseID: "orders", Access: "read_write"}}
	in := Inputs{
		From: &previous, To: target, PkgsKnown: true,
		FromRuntimeConfig: &state.DeploymentRuntimeConfig{},
		ToRuntimeConfig:   &state.DeploymentRuntimeConfig{Postgres: observed},
		FromMigration:     state.ReleasePostgresBindings{}, ToMigration: state.ReleasePostgresBindings{},
	}
	out := Compare(in)
	if out.Summary != "no changes found in available evidence (database binding coverage unknown)" ||
		out.Bindings.Runtime.FromKnown || !out.Bindings.Runtime.ToKnown ||
		len(out.Bindings.Runtime.Items) != 1 || out.Bindings.Runtime.Items[0].Change != "unknown" {
		t.Fatalf("missing runtime binding must remain unknown: %+v (%s)", out.Bindings, out.Summary)
	}

	in.FromRuntimeConfig.Postgres = state.ReleasePostgresBindings{}
	out = Compare(in)
	if out.Summary != "1 database binding" || out.Bindings.Runtime.Items[0].Change != api.ReleaseDiffAdded {
		t.Fatalf("known empty baseline should show a confirmed addition: %+v (%s)", out.Bindings, out.Summary)
	}

	in.FromMigration = nil
	out = Compare(in)
	if out.Summary != "1 database binding (database binding coverage unknown)" {
		t.Fatalf("missing migration binding should qualify the confirmed runtime change: %q", out.Summary)
	}
}
