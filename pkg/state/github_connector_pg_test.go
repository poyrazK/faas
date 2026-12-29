// adr: 20261101160300
package state_test

import (
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// The production trigger and preview switch of an app bound without a
// project live on its binding: every binding read returns them, a re-bind
// keeps them and an unbind clears them.
func TestPgStoreGitHubAppPolicy(t *testing.T) {
	store, ctx := pgStore(t)
	acct, err := store.CreateAccount(ctx, "github-trigger-pg@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "trigger-pg", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	installation := time.Now().UnixNano()%1_000_000_000 + 1
	bind := func() {
		t.Helper()
		if err := store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: acct.ID, BindingID: "bind-" + app.ID,
			InstallID: installation, RepoFullName: "acme/api", ProductionBranch: "main"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetGitHubAppProductionTrigger(ctx, app.ID, acct.ID, state.ProductionTriggerActions); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("unbound app: err = %v, want ErrNotFound", err)
	}
	bind()
	if err := store.SetGitHubAppProductionTrigger(ctx, app.ID, acct.ID, "bogus"); err == nil {
		t.Fatal("an invalid trigger was stored")
	}
	if err := store.SetGitHubAppProductionTrigger(ctx, app.ID, acct.ID, state.ProductionTriggerActions); err != nil {
		t.Fatal(err)
	}
	off := false
	if err := store.UpdateGitHubAppPolicy(ctx, app.ID, acct.ID, state.GitHubAppPolicyPatch{PreviewEnabled: &off}); err != nil {
		t.Fatal(err)
	}
	bind() // a re-bind keeps the policy
	byApp, err := store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID)
	if err != nil || byApp.ProductionTrigger != state.ProductionTriggerActions || !byApp.PreviewsOff {
		t.Fatalf("binding for app = %+v, %v", byApp, err)
	}
	byRepo, err := store.GithubInstallBindingForRepoBranchInstallation(ctx, "acme/api", "main", installation)
	if err != nil || byRepo.ProductionTrigger != state.ProductionTriggerActions || !byRepo.PreviewsOff {
		t.Fatalf("binding for repository = %+v, %v", byRepo, err)
	}
	all, err := store.ListGithubInstallBindingsForAccount(ctx, acct.ID)
	if err != nil || all[app.ID].ProductionTrigger != state.ProductionTriggerActions || !all[app.ID].PreviewsOff {
		t.Fatalf("account bindings = %+v, %v", all, err)
	}
	if err := store.DeleteGithubInstallBinding(ctx, app.ID); err != nil {
		t.Fatal(err)
	}
	bind()
	if after, err := store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID); err != nil || after.ProductionTrigger != "" || after.PreviewsOff {
		t.Fatalf("binding after unbind and bind = %+v, %v; want the webhook and previews on", after, err)
	}
}

// A renamed organization moves its installation's bindings and projects; a
// renamed repository moves its project too.
func TestPgStoreRenameGitHubAccountAndRepository(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "github-rename-pg@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	installation := time.Now().UnixNano()%1_000_000_000 + 1
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "rename-pg", Type: state.AppTypeApp, RAMMB: 256, MaxConcurrency: 1, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: acct.ID, BindingID: "bind-" + app.ID,
		InstallID: installation, RepoFullName: "Acme/api", ProductionBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "rename-pg", InstallID: installation,
		RepoFullName: "acme/web", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "rename-pg-other", InstallID: installation,
		RepoFullName: "acmesoft/web", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO agent_context_git_sources (account_id, name, installation_id, repository, branch)
		VALUES ($1, 'shop', $2, 'Acme/web', 'main'), ($1, 'soft', $2, 'acmesoft/web', 'main')`, acct.ID, installation); err != nil {
		t.Fatal(err)
	}
	followed := func(want string) {
		t.Helper()
		var got string
		if err := pool.QueryRow(ctx, `SELECT string_agg(repository, ' ' ORDER BY name) FROM agent_context_git_sources WHERE account_id = $1`, acct.ID).Scan(&got); err != nil || got != want {
			t.Fatalf("context packages follow %q, %v; want %q", got, err, want)
		}
	}

	if err := store.RenameGitHubAccount(ctx, installation, "acme", "acme-inc"); err != nil {
		t.Fatal(err)
	}
	followed("acme-inc/web acmesoft/web")
	if binding, err := store.GetGithubInstallBindingForApp(ctx, app.ID, acct.ID); err != nil || binding.RepoFullName != "acme-inc/api" {
		t.Fatalf("binding = %+v, %v; want acme-inc/api", binding, err)
	}
	if got, err := store.ProjectByID(ctx, project.ID); err != nil || got.RepoFullName != "acme-inc/web" {
		t.Fatalf("project = %+v, %v; want acme-inc/web", got, err)
	}
	if got, err := store.ProjectByID(ctx, other.ID); err != nil || got.RepoFullName != "acmesoft/web" {
		t.Fatalf("another owner's project = %+v, %v; want it unchanged", got, err)
	}

	if err := store.RenameGitHubRepository(ctx, installation, "acme-inc/web", "acme-inc/site"); err != nil {
		t.Fatal(err)
	}
	followed("acme-inc/site acmesoft/web")
	if got, err := store.ProjectByRepo(ctx, acct.ID, installation, "acme-inc/site"); err != nil || got.ID != project.ID {
		t.Fatalf("project by the new name = %+v, %v", got, err)
	}
}

// A context package that follows a branch says that its installation lost the
// repository, whichever way it was lost.
func TestPgStoreLostGitHubAccessFailsContextSyncs(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "github-context-pg@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	installation := time.Now().UnixNano()%1_000_000_000 + 1
	for name, tc := range map[string]struct {
		lose func() error
		want string
	}{
		"repository removed": {func() error { return store.RemoveGitHubRepositories(ctx, installation, []string{"acme/shop"}) }, "done failed"},
		"app uninstalled":    {func() error { return store.RevokeGitHubInstallation(ctx, installation) }, "failed failed"},
		"account disconnect": {func() error { return store.DisconnectGitHubAccountInstallation(ctx, acct.ID, installation) }, "failed failed"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := pool.Exec(ctx, `DELETE FROM agent_context_git_sources`); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO agent_context_git_sources (account_id, name, installation_id, repository, branch)
				VALUES ($1, 'docs', $2, 'acme/docs', 'main'), ($1, 'shop', $2, 'Acme/shop', 'main')`, acct.ID, installation); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO agent_context_git_syncs (account_id, name, state, finished_at)
				VALUES ($1, 'docs', 'done', now()), ($1, 'shop', 'done', now())`, acct.ID); err != nil {
				t.Fatal(err)
			}
			if err := tc.lose(); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := pool.QueryRow(ctx, `SELECT string_agg(state, ' ' ORDER BY name) FROM agent_context_git_syncs`).Scan(&got); err != nil || got != tc.want {
				t.Fatalf("syncs are %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
