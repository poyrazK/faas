package sched

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261201151132 — a schema run's VM receives only the credential it
// names.
func TestSchemaTaskSealedEnvKeepsOnlyTheNamedCredential(t *testing.T) {
	entries := []fcvm.SealedEnvEntry{
		{Key: "DATABASE_URL", Ciphertext: []byte("a")},
		{Key: "DATABASE_MIGRATION_URL", Ciphertext: []byte("b")},
		{Key: "STRIPE_SECRET_KEY", Ciphertext: []byte("c")},
	}
	task := state.AppTask{Kind: state.AppTaskKindSchema, Command: api.AppTaskSQLCommandFor("DATABASE_MIGRATION_URL", []byte("SELECT 1;"))}
	kept, err := schemaTaskSealedEnv(task, entries)
	if err != nil || len(kept) != 1 || kept[0].Key != "DATABASE_MIGRATION_URL" {
		t.Fatalf("kept = %+v, err = %v; want only DATABASE_MIGRATION_URL", kept, err)
	}
	task.Command = api.AppTaskSQLCommandFor("OTHER_MIGRATION_URL", []byte("SELECT 1;"))
	if kept, err := schemaTaskSealedEnv(task, entries); err == nil {
		t.Fatalf("an undelivered credential gave %+v", kept)
	}
	task.Command = []string{"printenv"}
	if kept, err := schemaTaskSealedEnv(task, entries); err == nil {
		t.Fatalf("a schema task without the SQL built-in gave %+v", kept)
	}
}
