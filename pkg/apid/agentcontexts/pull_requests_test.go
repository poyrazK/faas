package agentcontexts_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentcontexts"
)

// pullRequestFake is the repository the package follows.
type pullRequestFake struct {
	tree   map[string]string
	refuse error
	head   func() // runs while a request reads the branch
	opened []agentcontexts.PullRequest
}

func (f *pullRequestFake) publisher(t *testing.T) func() *agentcontexts.GitPublisher {
	dir := t.TempDir()
	return func() *agentcontexts.GitPublisher {
		return &agentcontexts.GitPublisher{
			Worker: &agentcontexts.GitWorker{TempDir: dir, Repos: agentcontexts.GitRepositories{
				Head: func(_ context.Context, _ string, installation int64, repository, branch string) (string, bool, error) {
					if f.head != nil {
						f.head()
					}
					return sha2, installation == 42 && repository == "acme/shop" && branch == "release", nil
				},
				Archive: func(context.Context, string, int64, string, string, int64) (io.ReadCloser, func() bool, error) {
					return io.NopCloser(bytes.NewReader(gitArchive(t, f.tree))), func() bool { return false }, nil
				},
			}},
			Open: func(_ context.Context, _ string, _ api.AgentContextGitSource, pr agentcontexts.PullRequest) (api.AgentContextPullRequest, error) {
				if f.refuse != nil {
					return api.AgentContextPullRequest{}, f.refuse
				}
				f.opened = append(f.opened, pr)
				return api.AgentContextPullRequest{Number: 7, URL: "https://github.com/acme/shop/pull/7"}, nil
			},
		}
	}
}

func TestHandlerProposalPullRequest(t *testing.T) {
	st, pool := openStoreWithPool(t)
	// AGENTS.md is a link: the change must reach the file behind it.
	repo := &pullRequestFake{tree: map[string]string{"ctx/AGENTS.md": "-> CLAUDE.md", "ctx/CLAUDE.md": "Use Dialog.\n", "ctx/GEMINI.md": "Use Dialog.\n"}}
	srv := server(t, &agentcontexts.Handler{Store: st, Publisher: repo.publisher(t)})
	base := srv.URL + "/v1/agent-context-packages/shop"
	if resp, body := do(t, "POST", base+"/versions", tgz(t, map[string]string{"instructions/agents.md": "Use Dialog.\n"}), nil); resp.StatusCode != http.StatusCreated {
		t.Fatalf("push: %d %s", resp.StatusCode, body)
	}
	var p api.AgentContextProposal
	if resp, body := do(t, "POST", base+"/proposals", strings.NewReader(`{"correction":"Never use alert()."}`), &p); resp.StatusCode != http.StatusCreated {
		t.Fatalf("propose: %d %s", resp.StatusCode, body)
	}
	open := base + "/proposals/" + p.ID + "/pull-request"
	refused := func(step string, want int, code string) {
		t.Helper()
		if resp, body := do(t, "POST", open, nil, nil); resp.StatusCode != want || !strings.Contains(body, code) {
			t.Fatalf("%s: %d %s, want %d %s", step, resp.StatusCode, body, want, code)
		}
	}
	refused("no branch", http.StatusConflict, "agent_context_no_git_source")
	if _, err := pool.Exec(t.Context(), `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 42)`, acctID); err != nil {
		t.Fatal(err)
	}
	if resp, body := do(t, "PUT", base+"/git", strings.NewReader(`{"repository":"acme/shop","branch":"release","path":"ctx"}`), nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("connect: %d %s", resp.StatusCode, body)
	}
	repo.refuse = status.Error(codes.FailedPrecondition, "githubd: Contents write access is missing")
	refused("GitHub refuses", http.StatusConflict, "Contents write access is missing")
	repo.refuse = status.Error(codes.Unavailable, "secret detail")
	refused("GitHub is down", http.StatusBadGateway, "agent_context_github_unavailable")
	repo.refuse = nil

	// While one request reads the repository, the account's next is refused.
	repo.head = func() {
		repo.head = nil
		refused("another is open", http.StatusTooManyRequests, "agent_context_pull_requests_busy")
	}
	for range 2 { // Asking again answers the same and opens nothing.
		if resp, body := do(t, "POST", open, nil, &p); resp.StatusCode != http.StatusOK || p.PullRequest == nil || p.PullRequest.Number != 7 || len(repo.opened) != 1 {
			t.Fatalf("open: %d %s, opened %d", resp.StatusCode, body, len(repo.opened))
		}
	}
	pr := repo.opened[0]
	if pr.Base != "release" || pr.Commit != sha2 || pr.Branch != "gregale/agent/context-"+p.ID || len(pr.Files) != 2 || pr.Files[1].Path != "ctx/GEMINI.md" || string(pr.Files[1].Content) != string(pr.Files[0].Content) || pr.Files[0].Path != "ctx/CLAUDE.md" ||
		string(pr.Files[0].Content) != "Use Dialog.\n\n## Correction\n\nNever use alert().\n" {
		t.Fatalf("pull request %+v", pr)
	}

	var stale api.AgentContextProposal
	if resp, body := do(t, "POST", base+"/proposals", strings.NewReader(`{"correction":"Prefer toasts.","path":"instructions/agents.md"}`), &stale); resp.StatusCode != http.StatusCreated {
		t.Fatalf("second proposal: %d %s", resp.StatusCode, body)
	}
	repo.tree["ctx/CLAUDE.md"], repo.tree["ctx/GEMINI.md"] = "Use Sheet.\n", "Use Sheet.\n"
	open = base + "/proposals/" + stale.ID + "/pull-request"
	refused("the branch moved", http.StatusConflict, "agent_context_proposal_stale")
	if resp, _ := do(t, "POST", base+"/proposals/"+stale.ID+"/discard", nil, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("discard: %d", resp.StatusCode)
	}
	refused("discarded", http.StatusConflict, "agent_context_proposal_state")
}

func TestHandlerPullRequestWithoutGitHub(t *testing.T) {
	srv := server(t, &agentcontexts.Handler{Store: openStore(t)})
	if resp, body := do(t, "POST", srv.URL+"/v1/agent-context-packages/shop/proposals/"+acctID+"/pull-request", nil, nil); resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
}
