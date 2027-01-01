package githubd

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

type syncRequests struct {
	got, builds   []agentcontexts.GitChange
	err, buildErr error
	allowed       bool
}

func (s *syncRequests) RequestPushBuilds(_ context.Context, c agentcontexts.GitChange, allowed func(string, api.Plan) bool) (int64, error) {
	s.allowed = allowed("acct", api.PlanPro)
	s.builds = append(s.builds, c)
	return 1, s.buildErr
}

func (s *syncRequests) RequestGitSyncs(_ context.Context, c agentcontexts.GitChange) (int64, error) {
	s.got = append(s.got, c)
	return 1, s.err
}

const contextSHA = "0123456789abcdef0123456789abcdef01234567"

func contextPullBody(action, state, headRepo string) string {
	return `{"action":"` + action + `","number":7,"pull_request":{"state":"` + state + `","head":{"sha":"` + contextSHA +
		`","ref":"feature","repo":{"full_name":"` + headRepo + `"}},"base":{"ref":"main","repo":{"full_name":"octo/api"}}},` +
		`"repository":{"full_name":"octo/api"},"installation":{"id":42}}`
}

func contextPushBody(ref string, deleted bool) string {
	body := `{"ref":"` + ref + `","after":"` + contextSHA + `","repository":{"full_name":"octo/api"},"installation":{"id":42}`
	if deleted {
		body += `,"deleted":true`
	}
	return body + "}"
}

func TestWebhookRequestsAgentContextSyncs(t *testing.T) {
	branch := agentcontexts.GitChange{InstallationID: 42, Repository: "octo/api", Branch: "main"}
	pull := branch
	pull.PullRequest, pull.Commit = 7, contextSHA
	closed := pull
	closed.Closed = true
	for name, tc := range map[string]struct {
		kind, body string
		want       *agentcontexts.GitChange
	}{
		"push":               {"push", contextPushBody("refs/heads/main", false), &branch},
		"deleted branch":     {"push", contextPushBody("refs/heads/main", true), nil},
		"tag":                {"push", contextPushBody("refs/tags/v1.2.3", false), nil},
		"opened":             {"pull_request", contextPullBody("opened", "open", "octo/api"), &pull},
		"new commits":        {"pull_request", contextPullBody("synchronize", "open", "octo/api"), &pull},
		"fork":               {"pull_request", contextPullBody("opened", "open", "stranger/api"), nil},
		"closed":             {"pull_request", contextPullBody("closed", "closed", "octo/api"), &closed},
		"pushed when closed": {"pull_request", contextPullBody("synchronize", "closed", "octo/api"), nil},
	} {
		t.Run(name, func(t *testing.T) {
			svc := NewService(slog.New(slog.NewTextHandler(io.Discard, nil)))
			svc.Bindings = &stubBindings{}
			syncs := &syncRequests{}
			svc.AgentContexts = syncs
			// No app is bound; the sync is requested all the same. Later
			// handling may still refuse a delivery that requests none.
			if err := svc.HandleWebhookEvent(context.Background(), tc.kind, []byte(tc.body)); err != nil && tc.want != nil && !IsNoBinding(err) && !errors.Is(err, ErrIgnored) {
				t.Fatal(err)
			}
			if tc.want == nil && len(syncs.got) != 0 || tc.want != nil && (len(syncs.got) != 1 || syncs.got[0] != *tc.want) {
				t.Fatalf("requested %+v, want %+v", syncs.got, tc.want)
			}
			// Only a push moves a branch.
			if push := tc.want == &branch; push && (len(syncs.builds) != 1 || syncs.builds[0] != branch) || !push && len(syncs.builds) != 0 {
				t.Fatalf("requested builds %+v", syncs.builds)
			}
		})
	}
}

func TestWebhookRetriesWhenTheSyncRequestFails(t *testing.T) {
	down := errors.New("database is down")
	for _, requests := range []*syncRequests{{err: down}, {buildErr: down}} {
		svc := NewService(slog.New(slog.NewTextHandler(io.Discard, nil)))
		svc.Bindings = &stubBindings{}
		svc.AgentContexts = requests
		err := svc.HandleWebhookEvent(context.Background(), "push", []byte(contextPushBody("refs/heads/main", false)))
		if err == nil || !strings.Contains(err.Error(), "database is down") || IsNoBinding(err) {
			t.Fatalf("err = %v", err)
		}
	}
}

type adoptedInstallations struct{ got map[int64][]string }

func (a *adoptedInstallations) AdoptInstallation(_ context.Context, id int64, repositories []string) error {
	a.got[id] = repositories
	return nil
}

// The periodic sync offers each installation's repositories to the packages
// whose own installation is gone, so they do not wait for the next push.
func TestInstallationSyncerOffersRepositoriesToAgentContexts(t *testing.T) {
	store := &syncStoreFake{installs: []state.GitHubInstall{{AccountID: "acct-1", InstallationID: 42}, {AccountID: "acct-2", InstallationID: 43}},
		bindings: map[int64][]state.GitHubBinding{}, bindingErr: map[int64]error{}, removeErr: map[int64]error{}, recordErr: map[int64]error{}}
	client := &syncClientFake{byInstall: map[int64][]githubdgrpc.Repo{42: {{ID: 7, FullName: "Acme/shop"}}}, errs: map[int64]error{43: errors.New("gone")}}
	adopted := &adoptedInstallations{got: map[int64][]string{}}
	syncer := NewInstallationSyncer(store, client)
	syncer.AgentContexts = adopted
	if _, err := syncer.SyncOnce(t.Context()); err == nil {
		t.Fatal("the unreadable installation was not reported")
	}
	if len(adopted.got) != 1 || len(adopted.got[42]) != 1 || adopted.got[42][0] != "Acme/shop" {
		t.Fatalf("offered %v", adopted.got)
	}
}

// With agent-contexts off for an account, a push builds none of its contexts.
func TestPushBuildsNeedTheCapability(t *testing.T) {
	for _, on := range []bool{true, false} {
		svc := NewService(slog.New(slog.NewTextHandler(io.Discard, nil)))
		svc.Bindings = &stubBindings{}
		requests := &syncRequests{}
		svc.AgentContexts = requests
		svc.CapabilityAllowed = func(capability string, s platformflags.Subject) bool {
			return capability != CapabilityAgentContexts || on && s.AccountID == "acct" && s.Plan == string(api.PlanPro)
		}
		err := svc.HandleWebhookEvent(context.Background(), "push", []byte(contextPushBody("refs/heads/main", false)))
		if err != nil && !IsNoBinding(err) || len(requests.builds) != 1 || requests.allowed != on {
			t.Fatalf("capability %v: allowed %v, %v", on, requests.allowed, err)
		}
	}
}
