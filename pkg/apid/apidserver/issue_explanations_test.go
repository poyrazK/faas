// adr: 20261223090000
package apidserver_test

import (
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// Explaining an issue needs both the agents capability and its own: with
// either off, the routes answer like unregistered ones and Issues is
// unaffected.
func TestIssueExplanationsNeedTheAgentsCapability(t *testing.T) {
	e := entityAPISetup(t)
	if err := e.s.InstallCapabilityGate(); err != nil {
		t.Fatal(err)
	}
	e.s.ConfigureAgentsForTest()
	const path = "/v1/apps/shop/issues/00000000-0000-4000-8000-0000000000aa/explanations"
	release := func(id string) {
		allow := true
		e.s.SeedPlatformFlag(capabilityFlag(t, id), platformflags.Definition{Enabled: true,
			Rules: []platformflags.Rule{{ID: "explain-test", Accounts: []string{e.acct.ID}, Value: &allow}}})
	}
	hidden := func(when string) {
		t.Helper()
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			assertUnregisteredRoute(t, e.do(t, method, path, nil, nil))
		}
		assertUnregisteredRoute(t, e.do(t, http.MethodGet, path+"/00000000-0000-4000-8000-0000000000bb", nil, nil))
		if t.Failed() {
			t.Fatal(when)
		}
	}
	hideAgents(t, e.s)
	hidden("before any release")
	release("issue-explanations")
	hidden("without agents")
	release("agents")
	// The gate lets the request through; the app itself does not exist.
	res := e.do(t, http.MethodGet, path, nil, nil)
	if res.Code != http.StatusNotFound || res.Body.String() == e.do(t, http.MethodGet, "/v1/no-such-route", nil, nil).Body.String() {
		t.Fatalf("released = %d %s", res.Code, res.Body)
	}
}

// An app linked to a repository on its own, without a project, is the usual
// case (gregale github link); its issues are explained with source too.
func TestIssueRepositoryOfALinkedApp(t *testing.T) {
	e := entityAPISetup(t)
	ctx := t.Context()
	app, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	if repo, install := e.s.IssueRepository(ctx, e.acct, app); repo != "" || install != 0 {
		t.Fatalf("unlinked app reads %q through %d", repo, install)
	}
	if err := e.store.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AppID: app.ID, AccountID: e.acct.ID, BindingID: "shop-link", InstallID: 42,
		RepoFullName: "acme/shop", ProductionBranch: "main"}); err != nil {
		t.Fatal(err)
	}
	if repo, install := e.s.IssueRepository(ctx, e.acct, app); repo != "acme/shop" || install != 42 {
		t.Fatalf("linked app reads %q through %d", repo, install)
	}
	other := e.acct
	other.ID = "00000000-0000-4000-8000-0000000000cc"
	if repo, _ := e.s.IssueRepository(ctx, other, app); repo != "" {
		t.Fatalf("another account reads %q", repo)
	}
}
