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
