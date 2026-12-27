// adr: 20261027090010
package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakePullRequests struct {
	query githubdgrpc.PullRequestDiffQuery
	pr    githubdgrpc.PullRequestDiff
	err   error
}

func (f *fakePullRequests) GetPullRequestDiff(_ context.Context, q githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	f.query = q
	return f.pr, f.err
}

func TestAddPullRequest(t *testing.T) {
	commit := strings.Repeat("a", 40)
	claim := agentstore.Claim{RunID: "run-1", AccountID: "acct", Plan: "pro", TimeoutSec: 120, Template: "go",
		Harness: agentstore.Harness{Preset: "codex"}, Checkout: &agentstore.Checkout{Repository: "Acme/App", Commit: commit},
		GitHub: &agentstore.GitHubTarget{Repository: "acme/app", Number: 7, InstallationID: 42}}
	pr := githubdgrpc.PullRequestDiff{Title: "Fix it", Body: "why", BaseRef: "main", BaseSHA: strings.Repeat("b", 40), HeadSHA: commit, Diff: []byte("+x\n")}
	truncated, tooLarge, moved := pr, pr, pr
	moved.HeadSHA = strings.Repeat("c", 40)
	truncated.Truncated = true
	tooLarge.TooLarge, tooLarge.Diff = true, nil
	// More than one run's inputs may hold.
	oversized := pr
	oversized.Diff = make([]byte, 256<<20)
	for name, tc := range map[string]struct {
		pr    githubdgrpc.PullRequestDiff
		err   error
		state string
		files int
	}{
		"complete":     {pr: pr, state: "complete", files: 2},
		"truncated":    {pr: truncated, state: "truncated", files: 2},
		"other commit": {pr: moved, state: "complete", files: 2},
		"too large":    {pr: tooLarge, state: "too_large", files: 1},
		"an issue":     {err: status.Error(codes.NotFound, "no")},
		"GitHub fails": {err: errors.New("down")},
		"does not fit": {pr: oversized},
	} {
		t.Run(name, func(t *testing.T) {
			_, req, err := prepare(claim)
			if err != nil {
				t.Fatal(err)
			}
			before := len(req.Files)
			fake := &fakePullRequests{pr: tc.pr, err: tc.err}
			a := (&Agentd{log: slog.New(slog.DiscardHandler)}).WithPullRequests(fake)
			a.addPullRequest(context.Background(), claim, &req)
			if want := (githubdgrpc.PullRequestDiffQuery{AccountID: "acct", InstallationID: 42, Repository: "acme/app", Number: 7,
				HeadSHA: commit, MaxDiffBytes: api.AgentPullRequestDiffMaxBytes}); fake.query != want {
				t.Fatalf("query %+v", fake.query)
			}
			added := req.Files[before:]
			if len(added) != tc.files || req.Validate() != nil {
				t.Fatalf("%d files added", len(added))
			}
			if tc.files == 0 {
				return
			}
			var file struct {
				Number          int64  `json:"number"`
				Title           string `json:"title"`
				Description     string `json:"description"`
				HeadSHA         string `json:"head_sha"`
				Diff            string `json:"diff"`
				CheckoutMatches bool   `json:"checkout_matches"`
			}
			if err := json.Unmarshal(added[0].Content, &file); err != nil || added[0].Path != "pull_request.json" || file.Diff != tc.state ||
				file.Title != "Fix it" || file.Description != "why" || file.Number != 7 || file.HeadSHA != tc.pr.HeadSHA || file.CheckoutMatches != (tc.pr.HeadSHA == commit) {
				t.Fatalf("%s %+v %v", added[0].Path, file, err)
			}
			if tc.files == 2 && (added[1].Path != "pull_request.diff" || string(added[1].Content) != "+x\n") {
				t.Fatalf("diff %+v", added[1])
			}
		})
	}

	// A test case and a replay keep the commit they name.
	for trigger, exact := range map[string]bool{api.AgentRunTriggerTest: true, api.AgentRunTriggerDev: true, "api": false} {
		c, f := claim, &fakePullRequests{pr: pr}
		c.Trigger = trigger
		(&Agentd{log: slog.New(slog.DiscardHandler)}).WithPullRequests(f).addPullRequest(context.Background(), c, &agentrunproto.Request{})
		if f.query.HeadSHA != commit || f.query.ExactHead != exact {
			t.Fatalf("%s: query %+v", trigger, f.query)
		}
	}

	// Another repository's checkout says nothing about the pull request's
	// commit, and a run without a target never asks.
	other := claim
	other.Checkout = &agentstore.Checkout{Repository: "acme/lib", Commit: commit}
	fake := &fakePullRequests{pr: pr}
	a := (&Agentd{log: slog.New(slog.DiscardHandler)}).WithPullRequests(fake)
	a.addPullRequest(context.Background(), other, &agentrunproto.Request{})
	if fake.query.Number != 7 || fake.query.HeadSHA != "" {
		t.Fatalf("query %+v", fake.query)
	}
	*fake = fakePullRequests{}
	other.GitHub = nil
	a.addPullRequest(context.Background(), other, &agentrunproto.Request{})
	if fake.query.Number != 0 {
		t.Fatalf("a run without a target asked: %+v", fake.query)
	}
}
