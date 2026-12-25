package githubd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Comments that ask an agent for something (ADR-20261225190000). Anyone may
// comment on a public pull request, so githubd asks GitHub whether the author
// can push to the repository before it publishes the event a trigger waits for.

// agentCommentMaxResponse bounds one GitHub answer; pull requests carry their
// description.
const agentCommentMaxResponse = 2 << 20

const agentCommentCut = "\n\n[The rest of the comment was too long and is left out.]"

// agentCommentWire is an issue_comment delivery.
type agentCommentWire struct {
	Action       string              `json:"action"`
	Installation InstallationPayload `json:"installation"`
	Repository   struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
		Private       bool   `json:"private"`
	} `json:"repository"`
	Issue struct {
		Number      int       `json:"number"`
		State       string    `json:"state"`
		PullRequest *struct{} `json:"pull_request"`
	} `json:"issue"`
	Comment struct {
		ID   int64              `json:"id"`
		Body string             `json:"body"`
		User repairCommentActor `json:"user"`
	} `json:"comment"`
	Sender repairCommentActor `json:"sender"`
}

// agentComment is a person's request on an open pull request.
type agentComment struct {
	wire           agentCommentWire
	agent, request string
}

// decodeAgentComment returns ErrIgnored for a comment that asks no agent
// anything, or that a person did not write.
func decodeAgentComment(body []byte) (agentComment, error) {
	var wire agentCommentWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return agentComment{}, err
	}
	if wire.Action != "created" || wire.Issue.PullRequest == nil || wire.Issue.State != "open" ||
		wire.Sender.Type != "User" || wire.Comment.User.Type != "User" || wire.Sender.ID != wire.Comment.User.ID {
		return agentComment{}, ErrIgnored
	}
	agent, request, ok := api.ParseGitHubAgentComment(wire.Comment.Body)
	if !ok {
		return agentComment{}, ErrIgnored
	}
	if wire.Installation.ID <= 0 || wire.Repository.ID <= 0 || wire.Issue.Number <= 0 || wire.Comment.ID <= 0 || wire.Sender.ID <= 0 ||
		!validGitHubLogin(wire.Sender.Login) || !api.ValidAgentRepository(wire.Repository.FullName) {
		return agentComment{}, errors.New("invalid GitHub comment identity")
	}
	if clean := truncateUTF8(request, api.GitHubEventRequestMaxBytes); len(clean) == api.GitHubEventRequestMaxBytes || len(request) > api.GitHubEventRequestMaxBytes {
		request = truncateUTF8(request, api.GitHubEventRequestMaxBytes-len(agentCommentCut)) + agentCommentCut
	} else {
		request = clean
	}
	return agentComment{wire: wire, agent: agent, request: request}, nil
}

// validGitHubLogin accepts a person's login. Enterprise managed users have an
// underscore in theirs.
func validGitHubLogin(login string) bool {
	return login != "" && len(login) <= 100 && !strings.ContainsFunc(login, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_'
	})
}

// AgentCommentClient reads what a comment's delivery leaves out.
type AgentCommentClient interface {
	// CanPush reports whether the person can push to the repository now.
	CanPush(ctx context.Context, installation int64, repository, login string, userID int64) (bool, error)
	// PullRequest reads the pull request in the shape of its deliveries; ok is
	// false when it does not exist.
	PullRequest(ctx context.Context, installation int64, repository string, number int) (pr gitHubPullRequestWire, ok bool, err error)
}

type httpAgentComments struct {
	tokens *TokenCache
	client HTTPClient
}

// NewHTTPAgentComments reads through the GitHub REST API with the
// installation's token.
func NewHTTPAgentComments(tokens *TokenCache, client HTTPClient) AgentCommentClient {
	if client == nil {
		client = NewHTTPClient()
	}
	return &httpAgentComments{tokens: tokens, client: client}
}

func (c *httpAgentComments) CanPush(ctx context.Context, installation int64, repository, login string, userID int64) (bool, error) {
	var got struct {
		Permission string             `json:"permission"`
		User       repairCommentActor `json:"user"`
	}
	ok, err := c.get(ctx, installation, repository, "/collaborators/"+url.PathEscape(login)+"/permission", &got)
	if err != nil || !ok {
		return false, err
	}
	// GitHub reports maintain as write, and triage as read.
	return got.User.ID == userID && got.User.Type == "User" && (got.Permission == "write" || got.Permission == "admin"), nil
}

func (c *httpAgentComments) PullRequest(ctx context.Context, installation int64, repository string, number int) (gitHubPullRequestWire, bool, error) {
	var wire gitHubPullRequestWire
	ok, err := c.get(ctx, installation, repository, fmt.Sprintf("/pulls/%d", number), &wire.PullRequest)
	return wire, ok, err
}

// get reads one object of the repository. It reports false when GitHub says
// the App cannot see it, which a retry does not change.
func (c *httpAgentComments) get(ctx context.Context, installation int64, repository, path string, out any) (bool, error) {
	token, err := c.tokens.Token(ctx, installation)
	if err != nil {
		return false, fmt.Errorf("githubd: installation token: %w", err)
	}
	owner, repo, _ := strings.Cut(repository, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, GitHubAPI+"/repos/"+url.PathEscape(owner)+"/"+url.PathEscape(repo)+path, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faas-githubd/1.0")
	resp, err := c.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("githubd: read %s: %w", repository, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return false, nil
	case resp.StatusCode != http.StatusOK:
		// A 403 may be a rate limit, so it is tried again too.
		return false, fmt.Errorf("githubd: read %s: GitHub status %d", repository, resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, agentCommentMaxResponse)).Decode(out); err != nil {
		return false, fmt.Errorf("githubd: decode GitHub's answer: %w", err)
	}
	return true, nil
}

// handleAgentComment publishes a request from a person who can push. Anyone
// else's is dropped without an answer, so a stranger cannot make the App write.
func (s *Service) handleAgentComment(ctx context.Context, body []byte) error {
	comment, err := decodeAgentComment(body)
	if errors.Is(err, ErrIgnored) {
		return nil
	}
	if err != nil {
		return unprocessableWebhook(err)
	}
	deliveryID := strings.ToLower(webhookDeliveryID(ctx))
	if s.AutomationEvents == nil || s.AgentComments == nil || deliveryID == "" {
		return nil
	}
	wire := comment.wire
	repository, author := wire.Repository.FullName, wire.Sender
	log := s.Log.With("delivery_id", deliveryID, "repo", repository, "pr_number", wire.Issue.Number, "agent", comment.agent)
	allowed, err := s.AgentComments.CanPush(ctx, wire.Installation.ID, repository, author.Login, author.ID)
	if err != nil {
		return fmt.Errorf("githubd: check a comment's author: %w", err)
	}
	if !allowed {
		log.Info("githubd: comment for an agent ignored: its author cannot push to the repository")
		return nil
	}
	pr, found, err := s.AgentComments.PullRequest(ctx, wire.Installation.ID, repository, wire.Issue.Number)
	if err != nil {
		return fmt.Errorf("githubd: read a commented pull request: %w", err)
	}
	if !found || pr.PullRequest.State != "open" {
		log.Info("githubd: comment for an agent ignored: the pull request is not open")
		return nil
	}
	pr.Repository, pr.Installation = wire.Repository, wire.Installation
	full := pr.event()
	event := api.GitHubPullRequestCommentEvent{InstallationID: full.InstallationID, Repository: full.Repository, PullRequest: full.PullRequest,
		Comment: api.GitHubEventComment{ID: wire.Comment.ID, Author: author.Login, Agent: comment.agent, Request: comment.request}}
	if err := event.Validate(); err != nil {
		return unprocessableWebhook(err)
	}
	return s.publishAgentComment(ctx, deliveryID, event)
}

func (s *Service) publishAgentComment(ctx context.Context, deliveryID string, event api.GitHubPullRequestCommentEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("githubd: encode comment event: %w", err)
	}
	err = s.AutomationEvents.PublishAutomationEvent(ctx, AutomationEvent{DeliveryID: deliveryID,
		InstallationID: event.InstallationID, Type: api.GitHubPullRequestCommentEventType, Data: data})
	if errors.Is(err, ErrAutomationEventRejected) {
		s.Log.Warn("githubd: apid refused a comment for an agent", "delivery_id", deliveryID, "err", err)
		return nil
	}
	if err != nil {
		return fmt.Errorf("githubd: forward a comment to automations: %w", err)
	}
	return nil
}
