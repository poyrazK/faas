// adr: 20261019120004
package state_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

type projectComposeDatastoreTestStore interface {
	state.ProjectComposeDatastoreStore
	CreateAccount(context.Context, string, api.Plan) (state.Account, error)
	CreateProject(context.Context, state.Project) (state.Project, error)
}

// A project's recorded Compose datastores round-trip normalized; an
// unrecorded project reads as unrecorded, and another account sees nothing
// (ADR-20261019120004 amendment 2).
func TestProjectComposeDatastoreStores(t *testing.T) {
	for _, backend := range []string{"mem", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			ctx := t.Context()
			var s projectComposeDatastoreTestStore = state.NewMemStore()
			if backend == "postgres" {
				s = state.NewPgStore(pgtest.OpenMigrated(t))
			}
			account, err := s.CreateAccount(ctx, "compose-datastores-"+backend+"@example.test", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			project, err := s.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "shop"})
			if err != nil {
				t.Fatal(err)
			}
			if names, recorded, err := s.ProjectComposeDatastores(ctx, account.ID, project.ID); err != nil || recorded || len(names) != 0 {
				t.Fatalf("unrecorded project = %v %v %v", names, recorded, err)
			}
			if err := s.SetProjectComposeDatastores(ctx, account.ID, project.ID, []string{"Cache", "db", "cache"}); err != nil {
				t.Fatal(err)
			}
			names, recorded, err := s.ProjectComposeDatastores(ctx, account.ID, project.ID)
			if err != nil || !recorded || !slices.Equal(names, []string{"cache", "db"}) {
				t.Fatalf("recorded = %v %v %v", names, recorded, err)
			}
			if err := s.SetProjectComposeDatastores(ctx, account.ID, project.ID, nil); err != nil {
				t.Fatal(err)
			}
			if names, recorded, err := s.ProjectComposeDatastores(ctx, account.ID, project.ID); err != nil || !recorded || len(names) != 0 {
				t.Fatalf("emptied = %v %v %v, want recorded and empty", names, recorded, err)
			}
			other := uuid.NewString()
			if err := s.SetProjectComposeDatastores(ctx, other, project.ID, []string{"db"}); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("another account wrote the record: %v", err)
			}
			if err := s.SetProjectComposeDatastores(ctx, account.ID, project.ID, []string{" "}); !errors.Is(err, state.ErrInvalidArgument) {
				t.Fatalf("blank name = %v", err)
			}
		})
	}
}
