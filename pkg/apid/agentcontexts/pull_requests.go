package agentcontexts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Proposals as pull requests (ADR-20261218233807 amendment 12). The draft's
// changes are put back into the files of the repository the package follows.
// Merging makes a version through the package's git sync.

// PullRequest is a pull request to open. Its paths are the repository's.
type PullRequest struct {
	Base, Commit, Branch, Marker, Title, Body string
	Files                                     []agentcontext.SourceChange
}

// GitPublisher opens pull requests; Open returns the one its branch already
// has.
type GitPublisher struct {
	Worker *GitWorker
	Open   func(ctx context.Context, accountID string, src api.AgentContextGitSource, pr PullRequest) (api.AgentContextPullRequest, error)
}

// ProposalPullRequestStore is the store part; *agentcontexts.Store has it.
type ProposalPullRequestStore interface {
	ProposalEdit(ctx context.Context, accountID, name, proposalID string) (store.ProposalEdit, error)
	SetProposalPullRequest(ctx context.Context, accountID, name, proposalID string, pr api.AgentContextPullRequest) (api.AgentContextProposal, error)
}

var _ ProposalPullRequestStore = (*store.Store)(nil)

const (
	// pullRequestTimeout is below apid's write timeout.
	pullRequestTimeout = 3 * time.Minute
	// proposalBranchPrefix is under the prefix githubd keeps for agents.
	proposalBranchPrefix = "gregale/agent/context-"
)

// pullSlots bounds the pull requests being opened, each of which downloads a
// repository: api.AgentContextPullRequestsMax, and one of each account.
type pullSlots struct {
	mu       sync.Mutex
	accounts map[string]bool
}

func (s *pullSlots) take(accountID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.accounts[accountID] || len(s.accounts) >= api.AgentContextPullRequestsMax {
		return false
	}
	if s.accounts == nil {
		s.accounts = map[string]bool{}
	}
	s.accounts[accountID] = true
	return true
}

func (s *pullSlots) give(accountID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.accounts, accountID)
}

// OpenProposalPullRequest answers POST …/proposals/{id}/pull-request. Asking
// again returns the same pull request.
func (h *Handler) OpenProposalPullRequest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, ok := pathName(w, r)
	if !ok {
		return
	}
	s, ok := h.store(w)
	if !ok {
		return
	}
	proposals, ok := s.(ProposalPullRequestStore)
	var publisher *GitPublisher
	if h.Publisher != nil {
		publisher = h.Publisher()
	}
	if !ok || publisher == nil {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Pull requests are unavailable on this control-plane host")
		return
	}
	if !h.pulls.take(acct.ID) {
		w.Header().Set("Retry-After", "10")
		problem(w, http.StatusTooManyRequests, "agent_context_pull_requests_busy",
			fmt.Sprintf("One proposal of an account becomes a pull request at a time, and %d of all accounts; try again when the other request has ended (docs/agent-context-packages.md)", api.AgentContextPullRequestsMax))
		return
	}
	defer h.pulls.give(acct.ID)
	ctx, cancel := context.WithTimeout(r.Context(), pullRequestTimeout)
	defer cancel()
	p, err := publisher.open(ctx, proposals, acct, name, r.PathValue("id"))
	if h.failPullRequest(w, r, err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, p)
}

func (g *GitPublisher) open(ctx context.Context, s ProposalPullRequestStore, acct state.Account, name, proposalID string) (api.AgentContextProposal, error) {
	edit, err := s.ProposalEdit(ctx, acct.ID, name, proposalID)
	if err != nil || edit.Proposal.PullRequest != nil {
		return edit.Proposal, err
	}
	src := edit.Source
	head, found, err := g.Worker.Repos.Head(ctx, acct.ID, src.InstallationID, src.Repository, src.Branch)
	if err != nil {
		return edit.Proposal, refused(err, "%s cannot be read; check that the Gregale GitHub App has access to it", src.Repository)
	}
	if !found {
		return edit.Proposal, &syncError{codeGitUnreadable, fmt.Sprintf("%s has no branch %s", src.Repository, src.Branch)}
	}
	tree, err := g.Worker.read(ctx, store.GitSyncWork{AccountID: acct.ID, Plan: acct.Plan, Source: src}, head)
	if err != nil {
		return edit.Proposal, err
	}
	changes, err := agentcontext.SourceChanges(tree, edit.Base, edit.Draft)
	if err != nil {
		return edit.Proposal, err
	}
	pr := PullRequest{Base: src.Branch, Commit: head, Branch: proposalBranchPrefix + edit.Proposal.ID, Marker: "agent-context-" + edit.Proposal.ID}
	pr.Title, pr.Body = agentcontext.ProposalPullRequest(edit.Proposal, src.Path, changes)
	for _, c := range changes {
		c.Path = path.Join(src.Path, c.Path)
		pr.Files = append(pr.Files, c)
	}
	opened, err := g.Open(ctx, acct.ID, src, pr)
	if err != nil {
		return edit.Proposal, pullRequestRefused(err)
	}
	return s.SetProposalPullRequest(ctx, acct.ID, name, edit.Proposal.ID, opened)
}

// pullRequestRefused shows the owner what GitHub refuses for good.
func pullRequestRefused(err error) error {
	switch st, _ := status.FromError(err); st.Code() {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		return &syncError{"agent_context_pull_request_refused", strings.TrimPrefix(st.Message(), "githubd: ")}
	}
	return fmt.Errorf("open the pull request: %w", err)
}

// failPullRequest maps errors: what the owner can fix is a conflict, and a
// GitHub or githubd that does not answer is a bad gateway.
func (h *Handler) failPullRequest(w http.ResponseWriter, r *http.Request, err error) bool {
	var p *agentcontext.Problem
	var s *syncError
	_, remote := status.FromError(errors.Unwrap(err))
	switch {
	case err == nil:
		return false
	case errors.As(err, &p):
		problem(w, http.StatusConflict, p.Code, p.Message)
	case errors.As(err, &s):
		problem(w, http.StatusConflict, s.code, s.message)
	case errors.Is(err, store.ErrNoGitSource):
		problem(w, http.StatusConflict, "agent_context_no_git_source",
			"The package follows no branch, so there is no repository to open a pull request in; connect one with `gregale agent package git connect`")
	case errors.Is(err, store.ErrProposalState):
		problem(w, http.StatusConflict, "agent_context_proposal_state", "Only a ready or promoted proposal can become a pull request")
	case remote && errors.Unwrap(err) != nil:
		if h.Log != nil {
			h.Log.WarnContext(r.Context(), "agent contexts: open a pull request", "err", err)
		}
		problem(w, http.StatusBadGateway, "agent_context_github_unavailable", "GitHub could not be reached; try again")
	default:
		return h.failNeed(w, r, "open context proposal pull request", err)
	}
	return true
}
