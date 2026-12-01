package state_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectEnvironmentConfigExpectedVersionMemory(t *testing.T) {
	testProjectEnvironmentConfigExpectedVersion(t, state.NewMemStore())
}

// ADR-20261128195037 §1.6: `environment env set --plain` edits one key of
// the configuration document; a write that names the version it read fails
// when another version was stored since, so concurrent edits never lose a key.
func testProjectEnvironmentConfigExpectedVersion(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	acct, err := store.CreateAccount(ctx, "env-config-cas-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "env-config-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: "staging"}); err != nil {
		t.Fatal(err)
	}
	write := func(doc string, expected *int64) (state.ProjectEnvironmentConfig, error) {
		values, hash, err := api.NormalizeProjectEnvironmentConfig(json.RawMessage(doc))
		if err != nil {
			t.Fatal(err)
		}
		return store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: "staging",
			ConfigHash: hash, Values: values, ExpectedVersion: expected,
		})
	}
	version := func(v int64) *int64 { return &v }

	first, err := write(`{"LOG_LEVEL":"info"}`, version(0))
	if err != nil || first.Version != 1 {
		t.Fatalf("first write = %+v, %v; want version 1", first, err)
	}
	if _, err := write(`{"LOG_LEVEL":"debug"}`, version(0)); !errors.Is(err, state.ErrProjectEnvironmentConfigChanged) {
		t.Fatalf("stale write err = %v, want ErrProjectEnvironmentConfigChanged", err)
	}
	second, err := write(`{"LOG_LEVEL":"debug"}`, version(1))
	if err != nil || second.Version != 2 {
		t.Fatalf("current write = %+v, %v; want version 2", second, err)
	}
	// Without ExpectedVersion the write is unconditional, as before.
	if third, err := write(`{"LOG_LEVEL":"warn"}`, nil); err != nil || third.Version != 3 {
		t.Fatalf("unconditional write = %+v, %v; want version 3", third, err)
	}
}
