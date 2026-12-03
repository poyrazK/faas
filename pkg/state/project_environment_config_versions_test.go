package state_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestProjectEnvironmentConfigVersionsMemory(t *testing.T) {
	testProjectEnvironmentConfigVersions(t, state.NewMemStore())
}

// ADR-20261128195037 §1.6: `environment env history` lists an environment's
// configuration versions newest first, bounded by limit, and only that
// environment's.
func testProjectEnvironmentConfigVersions(t *testing.T, store state.Store) {
	t.Helper()
	ctx := t.Context()
	lister, ok := store.(state.ProjectEnvironmentConfigVersionLister)
	if !ok {
		t.Fatalf("%T does not list configuration versions", store)
	}
	acct, err := store.CreateAccount(ctx, "env-config-history-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateAccount(ctx, "env-config-history-other-"+uuid.NewString()[:8]+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "env-history-" + uuid.NewString()[:8]})
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"staging", "qa"} {
		if _, err = store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: acct.ID, ProjectID: project.ID, Slug: slug}); err != nil {
			t.Fatal(err)
		}
	}
	write := func(environment, doc string) {
		t.Helper()
		values, hash, err := api.NormalizeProjectEnvironmentConfig(json.RawMessage(doc))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateProjectEnvironmentConfigVersion(ctx, state.ProjectEnvironmentConfig{
			AccountID: acct.ID, ProjectID: project.ID, EnvironmentSlug: environment, ConfigHash: hash, Values: values,
		}); err != nil {
			t.Fatal(err)
		}
	}

	empty, err := lister.ListProjectEnvironmentConfigVersions(ctx, acct.ID, project.ID, "staging", 20)
	if err != nil || len(empty) != 0 {
		t.Fatalf("no versions yet = %v, %v", empty, err)
	}
	write("staging", `{"LOG_LEVEL":"info"}`)
	write("qa", `{"LOG_LEVEL":"warn"}`)
	write("staging", `{"LOG_LEVEL":"debug"}`)
	write("staging", `{"LOG_LEVEL":"debug","REGION":"us"}`)

	tests := []struct {
		name  string
		env   string
		limit int
		want  []int64
	}{
		{name: "all newest first", env: "staging", limit: 20, want: []int64{3, 2, 1}},
		{name: "limit", env: "staging", limit: 2, want: []int64{3, 2}},
		{name: "other environment", env: "qa", limit: 20, want: []int64{1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lister.ListProjectEnvironmentConfigVersions(ctx, acct.ID, project.ID, tt.env, tt.limit)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d versions, want %v", len(got), tt.want)
			}
			for i, v := range got {
				if v.Version != tt.want[i] || v.ConfigHash == "" || len(v.Values) == 0 || v.CreatedAt.IsZero() {
					t.Fatalf("version %d = %+v, want version %d with hash, values and time", i, v, tt.want[i])
				}
			}
		})
	}
	var newest map[string]string
	got, err := lister.ListProjectEnvironmentConfigVersions(ctx, acct.ID, project.ID, "staging", 1)
	if err != nil || len(got) != 1 {
		t.Fatalf("newest = %v, %v", got, err)
	}
	if err := json.Unmarshal(got[0].Values, &newest); err != nil || newest["REGION"] != "us" {
		t.Fatalf("newest values = %s, %v", got[0].Values, err)
	}

	// Another account and a missing environment see nothing.
	if _, err := lister.ListProjectEnvironmentConfigVersions(ctx, other.ID, project.ID, "staging", 20); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("other account err = %v, want ErrNotFound", err)
	}
	if _, err := lister.ListProjectEnvironmentConfigVersions(ctx, acct.ID, project.ID, "preview", 20); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("missing environment err = %v, want ErrNotFound", err)
	}
}
