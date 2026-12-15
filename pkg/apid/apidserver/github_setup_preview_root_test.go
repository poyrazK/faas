package apidserver

import (
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestStandaloneGitHubSetupRejectsSecondaryPreviewVerifier(t *testing.T) {
	ctx := t.Context()
	store := state.NewMemStore()
	account, err := store.CreateAccount(ctx, "setup-preview-root@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	var apps []state.App
	for _, slug := range []string{"setup-first", "setup-second"} {
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp, Status: state.AppActive})
		if err != nil {
			t.Fatal(err)
		}
		apps = append(apps, app)
	}
	root, sibling := apps[0], apps[1]
	if root.ID > sibling.ID {
		root, sibling = sibling, root
	}
	if err := store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: root.ID, AccountID: account.ID,
		InstallID: 77, RepoFullName: "Acme/Preview", ProductionBranch: "main", BindingID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	server := &server{store: store}
	req := httptest.NewRequest("GET", "/?preview_repository=acme/preview&preview_installation=77&preview_branch=main", nil)
	if problem := server.checkStandalonePreviewRoot(req, sibling); problem == nil || problem.Code != "preview_verification_requires_root" {
		t.Fatalf("secondary app error = %+v", problem)
	}
	if problem := server.checkStandalonePreviewRoot(req, root); problem != nil {
		t.Fatalf("root app error = %+v", problem)
	}
	otherBranch := httptest.NewRequest("GET", "/?preview_repository=acme/preview&preview_installation=77&preview_branch=other", nil)
	if problem := server.checkStandalonePreviewRoot(otherBranch, sibling); problem != nil {
		t.Fatalf("unrelated branch error = %+v", problem)
	}
}
