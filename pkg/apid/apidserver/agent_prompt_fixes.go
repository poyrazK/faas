package apidserver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agents"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

// promptRepository opens the draft pull requests of prompt fixes
// (ADR-20261227160000 §3) in the repository an app is connected to.
type promptRepository struct {
	bindings interface {
		GitHubBindingForApp(ctx context.Context, appID string) (state.GitHubBinding, error)
	}
	head func(ctx context.Context, accountID string, installationID int64, repository, branch string) (string, bool, error)
	read func(ctx context.Context, accountID string, installationID int64, repository, commit string, max int64) (io.ReadCloser, func() bool, error)
	open githubdgrpc.AgentResultService
}

// newPromptRepository is nil where githubd cannot serve it.
func (s *server) newPromptRepository() agents.PromptRepository {
	open, ok := s.githubd.(githubdgrpc.AgentResultService)
	branches, ok1 := s.githubd.(interface {
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	if !ok || !ok1 {
		return nil
	}
	return &promptRepository{bindings: s.store, head: branches.GetBranchHead, read: s.agentContextArchive, open: open}
}

func (p *promptRepository) OpenPromptPullRequest(ctx context.Context, c agents.PromptChange) (api.AgentPromptFixPullRequest, error) {
	var none api.AgentPromptFixPullRequest
	b, err := p.bindings.GitHubBindingForApp(ctx, c.AppID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (b.AccountID != c.AccountID || b.RepoFullName == "") {
		return none, &agents.PromptRefused{Detail: "the agent's app is not connected to a GitHub repository; change the prompt file yourself"}
	}
	if err != nil {
		return none, fmt.Errorf("read the app's repository: %w", err)
	}
	commit, found, err := p.head(ctx, c.AccountID, b.InstallID, b.RepoFullName, b.ProductionBranch)
	if err != nil {
		return none, promptRefused(err)
	}
	if !found {
		return none, &agents.PromptRefused{Detail: fmt.Sprintf("%s has no branch %s", b.RepoFullName, b.ProductionBranch)}
	}
	file, err := p.promptFile(ctx, c, b, commit)
	if err != nil {
		return none, err
	}
	mode := agentrunproto.ModeFile
	if file.Executable {
		mode = agentrunproto.ModeExecutable
	}
	out, err := p.open.OpenAgentPullRequest(ctx, githubdgrpc.AgentTarget{AccountID: c.AccountID, InstallationID: b.InstallID, Repository: b.RepoFullName,
		Commit: commit, Marker: c.Marker}, githubdgrpc.AgentPullRequest{Branch: c.Branch, Title: c.Title, Body: c.Body, Base: b.ProductionBranch, Draft: true,
		Files: []githubdgrpc.AgentFileChange{{Path: file.Path, Mode: mode, Content: []byte(c.Prompt)}}})
	if err != nil {
		return none, promptRefused(err)
	}
	return api.AgentPromptFixPullRequest{Number: out.ID, URL: out.URL}, nil
}

// promptFile reads the repository into a temporary file: it is searched twice.
func (p *promptRepository) promptFile(ctx context.Context, c agents.PromptChange, b state.GitHubBinding, commit string) (agents.PromptFile, error) {
	body, truncated, err := p.read(ctx, c.AccountID, b.InstallID, b.RepoFullName, commit, api.AgentPromptFixArchiveMaxBytes)
	if err != nil {
		return agents.PromptFile{}, promptRefused(err)
	}
	defer func() { _ = body.Close() }()
	f, err := os.CreateTemp("", "gregale-prompt-fix-*")
	if err != nil {
		return agents.PromptFile{}, fmt.Errorf("stage the repository: %w", err)
	}
	defer func() { _ = f.Close(); _ = os.Remove(f.Name()) }()
	n, err := io.Copy(f, io.LimitReader(body, api.AgentPromptFixArchiveMaxBytes+1))
	if err != nil {
		return agents.PromptFile{}, fmt.Errorf("stage the repository: %w", err)
	}
	if n > api.AgentPromptFixArchiveMaxBytes || truncated() {
		return agents.PromptFile{}, &agents.PromptRefused{Detail: "the repository is too large to read; change the prompt file yourself"}
	}
	return agents.FindPromptFile(f, c.Agent, c.Base)
}

// promptRefused shows the owner what GitHub refuses for good.
func promptRefused(err error) error {
	switch st, _ := status.FromError(err); st.Code() {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		return &agents.PromptRefused{Detail: "GitHub refused the pull request: " + strings.TrimPrefix(st.Message(), "githubd: ")}
	}
	return fmt.Errorf("open the prompt fix's pull request: %w", err)
}

func (s *server) createAgentPromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.CreatePromptFix(w, r, acct)
	}
}

func (s *server) listAgentPromptFixes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ListPromptFixes(w, r, acct)
	}
}

func (s *server) getAgentPromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.GetPromptFix(w, r, acct)
	}
}

func (s *server) applyAgentPromptFix(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if h, ok := s.agentHandlers(w); ok {
		h.ApplyPromptFix(w, r, acct)
	}
}
