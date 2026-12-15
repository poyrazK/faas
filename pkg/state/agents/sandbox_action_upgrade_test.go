package agents_test

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/migrations"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

// A database may already support drag, check and browser request rules. Upgrading
// and rolling back workspace actions must preserve the installed browser set.
func TestAgentSandboxActionUpgrade(t *testing.T) {
	files := []string{
		"20261215173752070_sandbox_workspace_checkpoint.sql",
		"20261215173752080_sandbox_workspace_checkpoint_validate.sql",
		"20261215173752090_agent_artifact_actions.sql",
		"20261215173752100_agent_artifact_actions_validate.sql",
	}
	for _, tc := range []struct {
		name         string
		schema       string
		dragAndCheck bool
		requestRules bool
	}{
		{"v13", `CREATE TABLE sandbox_actions(kind text NOT NULL
			CONSTRAINT sandbox_actions_kind_v13_check CHECK (kind IN ('navigate')))`, false, false},
		{"v14", `CREATE TABLE sandbox_actions(kind text NOT NULL
			CONSTRAINT sandbox_actions_kind_v14_check CHECK (kind IN ('navigate','drag','check')))`, true, false},
		{"v15", `CREATE TABLE sandbox_actions(kind text NOT NULL
			CONSTRAINT sandbox_actions_kind_v15_check CHECK (kind IN ('navigate','drag','check','request_rules')))`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			pool := pgtest.Open(t)
			if _, err := pool.Exec(ctx, tc.schema); err != nil {
				t.Fatal(err)
			}
			apply := func(name string, up bool) {
				t.Helper()
				raw, err := migrations.FS.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				if err := pgtest.ExecMigration(ctx, t, pool, string(raw), up); err != nil {
					t.Fatalf("%s up=%t: %v", name, up, err)
				}
			}
			accepts := func(kind string, want bool) {
				t.Helper()
				_, err := pool.Exec(ctx, "INSERT INTO sandbox_actions(kind) VALUES ($1)", kind)
				var pgErr *pgconn.PgError
				if want && err != nil || !want && (!errors.As(err, &pgErr) || pgErr.Code != "23514") {
					t.Fatalf("kind %q, want accepted=%t, got %v", kind, want, err)
				}
			}
			check := func(upgraded bool) {
				t.Helper()
				accepts("navigate", true)
				accepts("drag", tc.dragAndCheck)
				accepts("check", tc.dragAndCheck)
				accepts("request_rules", tc.requestRules)
				accepts("workspace_checkpoint", upgraded)
				accepts("artifact_save", upgraded)
				accepts("artifact_import", upgraded)
				accepts("unknown_action", false)
			}
			check(false) // Seed existing actions before validating new constraints.
			for _, file := range files {
				apply(file, true)
			}
			check(true)
			for i := len(files) - 1; i >= 0; i-- {
				apply(files[i], false)
			}
			check(false)
		})
	}
}
