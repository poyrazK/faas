package apidserver_test

// adr: 20261227160000 §3 — the pull request changes the tested prompt file on
// the production branch, as a draft, and says why it cannot.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

type promptGitHub struct {
	githubdgrpc.AgentResultService // the other results are not asked for
	binding                        state.GitHubBinding
	bindingErr                     error
	noBranch                       bool
	truncated                      bool
	openErr                        error
	target                         githubdgrpc.AgentTarget
	pr                             githubdgrpc.AgentPullRequest
}

func (f *promptGitHub) GitHubBindingForApp(context.Context, string) (state.GitHubBinding, error) {
	return f.binding, f.bindingErr
}

func (f *promptGitHub) head(_ context.Context, _ string, _ int64, _, branch string) (string, bool, error) {
	return "commit-of-" + branch, !f.noBranch, nil
}

func (f *promptGitHub) read(context.Context, string, int64, string, string, int64) (io.ReadCloser, func() bool, error) {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{"gregale.yaml": "agents:\n  - name: triage\n    harness: { preset: codex }\n    prompt: p.md\n", "p.md": "Old"} {
		_ = tw.WriteHeader(&tar.Header{Name: "shop-1/" + name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	return io.NopCloser(&out), func() bool { return f.truncated }, nil
}

func (f *promptGitHub) OpenAgentPullRequest(_ context.Context, t githubdgrpc.AgentTarget, pr githubdgrpc.AgentPullRequest) (githubdgrpc.AgentResult, error) {
	f.target, f.pr = t, pr
	return githubdgrpc.AgentResult{ID: 12, URL: "https://github.com/acme/shop/pull/12"}, f.openErr
}

func TestPromptFixPullRequest(t *testing.T) {
	change := agents.PromptChange{AccountID: "acct", AppID: "app-1", Agent: "triage", Base: "Old", Prompt: "New", Branch: "gregale/agent/prompt-fix-1", Marker: "m", Title: "t", Body: "b"}
	for _, tc := range []struct {
		name    string
		change  func(*promptGitHub, *agents.PromptChange)
		refused string // empty: opened, unless retry
		retry   bool
	}{
		{name: "opened"},
		{name: "no repository", change: func(f *promptGitHub, _ *agents.PromptChange) { f.bindingErr = state.ErrNotFound }, refused: "not connected"},
		{name: "another account's", change: func(f *promptGitHub, _ *agents.PromptChange) { f.binding.AccountID = "other" }, refused: "not connected"},
		{name: "store down", change: func(f *promptGitHub, _ *agents.PromptChange) { f.bindingErr = errors.New("down") }, retry: true},
		{name: "no branch", change: func(f *promptGitHub, _ *agents.PromptChange) { f.noBranch = true }, refused: "no branch main"},
		{name: "too large", change: func(f *promptGitHub, _ *agents.PromptChange) { f.truncated = true }, refused: "too large"},
		{name: "prompt changed", change: func(_ *promptGitHub, c *agents.PromptChange) { c.Base = "Odd" }, refused: "has changed"},
		{name: "GitHub refuses", change: func(f *promptGitHub, _ *agents.PromptChange) {
			f.openErr = status.Error(codes.PermissionDenied, "githubd: no write access")
		}, refused: "no write access"},
		{name: "GitHub down", change: func(f *promptGitHub, _ *agents.PromptChange) { f.openErr = status.Error(codes.Unavailable, "x") }, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &promptGitHub{binding: state.GitHubBinding{AccountID: "acct", InstallID: 5, RepoFullName: "acme/shop", ProductionBranch: "main"}}
			c := change
			if tc.change != nil {
				tc.change(f, &c)
			}
			got, err := apidserver.NewPromptRepositoryForTest(f, f.head, f.read, f).OpenPromptPullRequest(t.Context(), c)
			var refused *agents.PromptRefused
			switch {
			case tc.refused != "":
				if !errors.As(err, &refused) || !strings.Contains(refused.Detail, tc.refused) {
					t.Fatalf("err = %v", err)
				}
			case tc.retry:
				if err == nil || errors.As(err, &refused) {
					t.Fatalf("err = %v", err)
				}
			default:
				if err != nil || got.Number != 12 || !f.pr.Draft || f.pr.Base != "main" || f.target.Commit != "commit-of-main" || len(f.pr.Files) != 1 ||
					f.pr.Files[0].Path != "p.md" || string(f.pr.Files[0].Content) != "New" {
					t.Fatalf("%+v %v, pull request %+v of %+v", got, err, f.pr, f.target)
				}
			}
		})
	}
}
