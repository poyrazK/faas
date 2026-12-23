package apidserver

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// A new project for a repository the account already deployed conflicts on
// the repository, not the slug (prod 2026-12-15: a fresh slug was reported
// as "Project slug collision"). projectOwningRepo names the existing project.
func TestProjectOwningRepoNamesTheRepositorysProject(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	acct, err := store.CreateAccount(ctx, "repo-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "brtrial", RepoFullName: "octo/trial", InstallID: 7, ProductionBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	s := &server{store: store}
	fresh := state.Project{AccountID: acct.ID, Slug: "journey", RepoFullName: "octo/trial", InstallID: 7, ProductionBranch: "main"}
	if _, err := store.CreateProject(ctx, fresh); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("CreateProject = %v; want ErrConflict from the repository", err)
	}
	owner, ok := s.projectOwningRepo(ctx, fresh)
	if !ok || owner.Slug != "brtrial" {
		t.Fatalf("projectOwningRepo = %q, %t; want brtrial", owner.Slug, ok)
	}

	for name, p := range map[string]state.Project{
		"no repository": {AccountID: acct.ID, Slug: "journey"},
		"other repo":    {AccountID: acct.ID, Slug: "journey", RepoFullName: "octo/other", InstallID: 7},
		"same project":  {AccountID: acct.ID, Slug: "brtrial", RepoFullName: "octo/trial", InstallID: 7},
		"no install":    {AccountID: acct.ID, Slug: "journey", RepoFullName: "octo/trial"},
	} {
		if owner, ok := s.projectOwningRepo(ctx, p); ok {
			t.Errorf("%s: projectOwningRepo = %q; want none", name, owner.Slug)
		}
	}
}
