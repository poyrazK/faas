package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Agent context packages (ADR-20261218233807 §1–§2).

const agentContextsPath = "/v1/agent-context-packages"

func agentContextPath(name string, rest ...string) string {
	p := agentContextsPath + "/" + url.PathEscape(name)
	for _, r := range rest {
		p += "/" + r
	}
	return p
}

// AgentContextVersionRef spells a version for a path: 0 is live.
func AgentContextVersionRef(version int) string {
	if version <= 0 {
		return "live"
	}
	return strconv.Itoa(version)
}

func escapeFilePath(p string) string {
	parts := strings.Split(p, "/")
	for i, s := range parts {
		parts[i] = url.PathEscape(s)
	}
	return strings.Join(parts, "/")
}

// contextRunHeaders carries the client's context run on reads; doBytes adds
// it itself.
func (c *Client) contextRunHeaders() http.Header {
	if c.contextRun == "" {
		return nil
	}
	return http.Header{AgentContextRunHeader: []string{c.contextRun}}
}

// PushAgentContext uploads a tar archive (gzip-compressed or not) as the
// next version of a package.
func (c *Client) PushAgentContext(ctx context.Context, name string, archive io.Reader, size int64, note string, live bool) (AgentContextPushResult, error) {
	var out AgentContextPushResult
	q := url.Values{}
	if note != "" {
		q.Set("note", note)
	}
	if live {
		q.Set("live", "true")
	}
	u := c.baseURL + agentContextPath(name, "versions")
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, archive)
	if err != nil {
		return out, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	err = c.doReq(c.uploadHTTP(), req, &out)
	return out, err
}

// ListAgentContexts lists the account's packages.
func (c *Client) ListAgentContexts(ctx context.Context) (AgentContextList, error) {
	var out AgentContextList
	return out, c.do(ctx, http.MethodGet, agentContextsPath, nil, &out)
}

// GetAgentContext returns one package.
func (c *Client) GetAgentContext(ctx context.Context, name string) (AgentContextPackage, error) {
	var out AgentContextPackage
	return out, c.do(ctx, http.MethodGet, agentContextPath(name), nil, &out)
}

// DeleteAgentContext deletes a package and its versions.
func (c *Client) DeleteAgentContext(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextPath(name), nil, nil)
}

// ListAgentContextVersions lists a package's versions, newest first.
func (c *Client) ListAgentContextVersions(ctx context.Context, name string) (AgentContextVersionList, error) {
	var out AgentContextVersionList
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "versions"), nil, &out)
}

// GetAgentContextVersion returns one version with its files; 0 is live.
func (c *Client) GetAgentContextVersion(ctx context.Context, name string, version int) (AgentContextVersion, error) {
	var out AgentContextVersion
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "versions", AgentContextVersionRef(version)), nil, &out)
}

// SetAgentContextLive makes a version live.
func (c *Client) SetAgentContextLive(ctx context.Context, name string, version int) (AgentContextPackage, error) {
	var out AgentContextPackage
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "live"), AgentContextLiveRequest{Version: version}, &out)
}

// RollBackAgentContext puts the previous live version back.
func (c *Client) RollBackAgentContext(ctx context.Context, name string) (AgentContextPackage, error) {
	var out AgentContextPackage
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "rollback"), nil, &out)
}

// DiffAgentContext compares version from with version to (0 is live).
func (c *Client) DiffAgentContext(ctx context.Context, name string, from, to int) (AgentContextDiff, error) {
	var out AgentContextDiff
	p := agentContextPath(name, "diff") + "?from=" + AgentContextVersionRef(from) + "&to=" + AgentContextVersionRef(to)
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// ResolveAgentContext resolves a version (0 is live) with its dependencies.
func (c *Client) ResolveAgentContext(ctx context.Context, name string, version int) (AgentContextResolution, error) {
	var out AgentContextResolution
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "versions", AgentContextVersionRef(version), "resolve"), nil, &out)
}

// GetAgentContextIndex returns a resolution's index and INDEX.md.
func (c *Client) GetAgentContextIndex(ctx context.Context, name string, version int) (AgentContextIndex, error) {
	var out AgentContextIndex
	return out, c.doWithHeaders(ctx, http.MethodGet, agentContextPath(name, "versions", AgentContextVersionRef(version), "index"), nil, &out, c.contextRunHeaders())
}

// ReadAgentContextFile returns one file of a version's resolution.
func (c *Client) ReadAgentContextFile(ctx context.Context, name string, version int, path string) ([]byte, error) {
	var out []byte
	err := c.doBytes(ctx, http.MethodGet, agentContextPath(name, "versions", AgentContextVersionRef(version), "files", escapeFilePath(path)), nil, &out)
	return out, err
}

// SearchAgentContext runs a keyword search over a version's resolution.
func (c *Client) SearchAgentContext(ctx context.Context, name string, version int, req AgentContextSearchRequest) (AgentContextSearchResult, error) {
	var out AgentContextSearchResult
	return out, c.doWithHeaders(ctx, http.MethodPost, agentContextPath(name, "versions", AgentContextVersionRef(version), "search"), req, &out, c.contextRunHeaders())
}

// Context runs and the inspector (ADR-20261218233807 §4–5).

const agentContextRunsPath = "/v1/agent-context-runs"

func agentContextRunPath(key string, rest ...string) string {
	p := agentContextRunsPath + "/" + url.PathEscape(key)
	for _, r := range rest {
		p += "/" + r
	}
	return p
}

// ListAgentContextRuns lists context runs, newest activity first; before
// is the previous page's Next cursor and limit 0 takes the server's.
func (c *Client) ListAgentContextRuns(ctx context.Context, before string, limit int) (AgentContextRunList, error) {
	var out AgentContextRunList
	q := url.Values{}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	p := agentContextRunsPath
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// GetAgentContextRun returns a run's timeline.
func (c *Client) GetAgentContextRun(ctx context.Context, key string) (AgentContextRunDetail, error) {
	var out AgentContextRunDetail
	return out, c.do(ctx, http.MethodGet, agentContextRunPath(key), nil, &out)
}

// GetAgentContextTurn returns one turn of a run with its segments.
func (c *Client) GetAgentContextTurn(ctx context.Context, key string, n int) (AgentContextTurn, error) {
	var out AgentContextTurn
	return out, c.do(ctx, http.MethodGet, agentContextRunPath(key, "turns", strconv.Itoa(n)), nil, &out)
}

// DiffAgentContextRuns compares a run with another.
func (c *Client) DiffAgentContextRuns(ctx context.Context, key, against string) (AgentContextRunDiff, error) {
	var out AgentContextRunDiff
	return out, c.do(ctx, http.MethodGet, agentContextRunPath(key, "diff")+"?against="+url.QueryEscape(against), nil, &out)
}

// SetAgentContextRunOutcome records a run's outcome, replacing any earlier.
func (c *Client) SetAgentContextRunOutcome(ctx context.Context, key string, req AgentContextOutcomeRequest) (AgentContextRun, error) {
	var out AgentContextRun
	return out, c.do(ctx, http.MethodPost, agentContextRunPath(key, "outcome"), req, &out)
}

// Context bindings (ADR-20261218233807 §3).

const agentContextBindingsPath = "/v1/agent-context-bindings"

// SetAgentContextBinding makes an app's AI binding inject a context.
func (c *Client) SetAgentContextBinding(ctx context.Context, slug, integrationID string, req PutAgentContextBindingRequest) (AgentContextBinding, error) {
	var out AgentContextBinding
	p := agentContextBindingsPath + "/" + url.PathEscape(slug) + "/" + url.PathEscape(integrationID)
	return out, c.do(ctx, http.MethodPut, p, req, &out)
}

// DeleteAgentContextBinding stops an app's AI binding injecting a context.
func (c *Client) DeleteAgentContextBinding(ctx context.Context, slug, integrationID string) error {
	return c.do(ctx, http.MethodDelete, agentContextBindingsPath+"/"+url.PathEscape(slug)+"/"+url.PathEscape(integrationID), nil, nil)
}

// SetHostedAgentContextBinding makes a hosted agent's model calls inject a
// context.
func (c *Client) SetHostedAgentContextBinding(ctx context.Context, agent string, req PutAgentContextBindingRequest) (AgentContextBinding, error) {
	var out AgentContextBinding
	return out, c.do(ctx, http.MethodPut, "/v1/agent-context-agent-bindings/"+url.PathEscape(agent), req, &out)
}

// DeleteHostedAgentContextBinding stops a hosted agent's model calls
// injecting a context.
func (c *Client) DeleteHostedAgentContextBinding(ctx context.Context, agent string) error {
	return c.do(ctx, http.MethodDelete, "/v1/agent-context-agent-bindings/"+url.PathEscape(agent), nil, nil)
}

// ListAgentContextBindings lists the account's context bindings.
func (c *Client) ListAgentContextBindings(ctx context.Context) (AgentContextBindingList, error) {
	var out AgentContextBindingList
	return out, c.do(ctx, http.MethodGet, agentContextBindingsPath, nil, &out)
}

// Needs and proposals (ADR-20261218233807 §6, §8).

const agentContextNeedsPath = "/v1/agent-context-needs"

// RecordAgentContextNeed records what a run's agent says its context lacks.
func (c *Client) RecordAgentContextNeed(ctx context.Context, key string, req AgentContextNeedRequest) (AgentContextNeed, error) {
	var out AgentContextNeed
	return out, c.do(ctx, http.MethodPost, agentContextRunPath(key, "needs"), req, &out)
}

// ListAgentContextNeeds groups needs by topic; status "" lists open ones.
func (c *Client) ListAgentContextNeeds(ctx context.Context, status string) (AgentContextNeedGroupList, error) {
	var out AgentContextNeedGroupList
	p := agentContextNeedsPath
	if status != "" {
		p += "?status=" + url.QueryEscape(status)
	}
	return out, c.do(ctx, http.MethodGet, p, nil, &out)
}

// AnswerAgentContextNeeds answers a topic's open needs into a draft version.
func (c *Client) AnswerAgentContextNeeds(ctx context.Context, req AgentContextNeedAnswerRequest) (AgentContextNeedAnswerResult, error) {
	var out AgentContextNeedAnswerResult
	return out, c.do(ctx, http.MethodPost, agentContextNeedsPath+"/answer", req, &out)
}

// DismissAgentContextNeeds dismisses a topic's open needs.
func (c *Client) DismissAgentContextNeeds(ctx context.Context, topic string) (AgentContextNeedDismissResult, error) {
	var out AgentContextNeedDismissResult
	return out, c.do(ctx, http.MethodPost, agentContextNeedsPath+"/dismiss", AgentContextNeedDismissRequest{Topic: topic}, &out)
}

// ProposeAgentContext proposes a correction to a package's live version.
func (c *Client) ProposeAgentContext(ctx context.Context, name string, req AgentContextProposalRequest) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "proposals"), req, &out)
}

// ListAgentContextProposals lists a package's proposals, newest first.
func (c *Client) ListAgentContextProposals(ctx context.Context, name string) (AgentContextProposalList, error) {
	var out AgentContextProposalList
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "proposals"), nil, &out)
}

// GetAgentContextProposal returns a proposal and the runs of its base.
func (c *Client) GetAgentContextProposal(ctx context.Context, name, id string) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "proposals", url.PathEscape(id)), nil, &out)
}

// PromoteAgentContextProposal makes a ready proposal's version live.
func (c *Client) PromoteAgentContextProposal(ctx context.Context, name, id string) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "proposals", url.PathEscape(id), "promote"), nil, &out)
}

// DiscardAgentContextProposal discards a proposal.
func (c *Client) DiscardAgentContextProposal(ctx context.Context, name, id string) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "proposals", url.PathEscape(id), "discard"), nil, &out)
}

// OpenAgentContextProposalPullRequest opens a pull request with a proposal's
// changes on the branch the package follows, or returns the one it opened.
func (c *Client) OpenAgentContextProposalPullRequest(ctx context.Context, name, id string) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "proposals", url.PathEscape(id), "pull-request"), nil, &out)
}

// EvaluateAgentContext starts a replay evaluation of a candidate version
// against the package's live version (ADR-20261218233807 §7.1).
func (c *Client) EvaluateAgentContext(ctx context.Context, name string, req AgentContextEvaluationRequest) (AgentContextEvaluation, error) {
	var out AgentContextEvaluation
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "evaluations"), req, &out)
}

// ListAgentContextEvaluations lists a package's evaluations, newest first.
func (c *Client) ListAgentContextEvaluations(ctx context.Context, name string) (AgentContextEvaluationList, error) {
	var out AgentContextEvaluationList
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "evaluations"), nil, &out)
}

// GetAgentContextEvaluation returns an evaluation with its items.
func (c *Client) GetAgentContextEvaluation(ctx context.Context, name, id string) (AgentContextEvaluation, error) {
	var out AgentContextEvaluation
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "evaluations", url.PathEscape(id)), nil, &out)
}

// StartAgentContextSuite starts a suite evaluation of a candidate version
// against the package's live version (ADR-20261218233807 §7.3).
func (c *Client) StartAgentContextSuite(ctx context.Context, name string, req AgentContextSuiteRequest) (AgentContextSuite, error) {
	var out AgentContextSuite
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "suites"), req, &out)
}

// ListAgentContextSuites lists a package's suites, newest first.
func (c *Client) ListAgentContextSuites(ctx context.Context, name string) (AgentContextSuiteList, error) {
	var out AgentContextSuiteList
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "suites"), nil, &out)
}

// GetAgentContextSuite returns a suite with its trials.
func (c *Client) GetAgentContextSuite(ctx context.Context, name, id string) (AgentContextSuite, error) {
	var out AgentContextSuite
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "suites", url.PathEscape(id)), nil, &out)
}

// CancelAgentContextSuite asks a pending or running suite to stop.
func (c *Client) CancelAgentContextSuite(ctx context.Context, name, id string) (AgentContextSuite, error) {
	var out AgentContextSuite
	return out, c.do(ctx, http.MethodDelete, agentContextPath(name, "suites", url.PathEscape(id)), nil, &out)
}

// PutAgentContextCanary starts or replaces a package canary (§7.2).
func (c *Client) PutAgentContextCanary(ctx context.Context, name string, req PutAgentContextCanaryRequest) (AgentContextCanary, error) {
	var out AgentContextCanary
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "canary"), req, &out)
}

// GetAgentContextCanary returns the package's latest canary and its arms.
func (c *Client) GetAgentContextCanary(ctx context.Context, name string) (AgentContextCanary, error) {
	var out AgentContextCanary
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "canary"), nil, &out)
}

// StopAgentContextCanary stops the package's active canary.
func (c *Client) StopAgentContextCanary(ctx context.Context, name string) (AgentContextCanary, error) {
	var out AgentContextCanary
	return out, c.do(ctx, http.MethodDelete, agentContextPath(name, "canary"), nil, &out)
}

// SetAgentContextSemanticSearch turns search by meaning on for a package.
func (c *Client) SetAgentContextSemanticSearch(ctx context.Context, name string, req AgentContextSemanticSearchRequest) (AgentContextSemanticSearch, error) {
	var out AgentContextSemanticSearch
	return out, c.do(ctx, http.MethodPut, agentContextPath(name, "semantic-search"), req, &out)
}

// GetAgentContextSemanticSearch returns a package's search by meaning.
func (c *Client) GetAgentContextSemanticSearch(ctx context.Context, name string) (AgentContextSemanticSearch, error) {
	var out AgentContextSemanticSearch
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "semantic-search"), nil, &out)
}

// DeleteAgentContextSemanticSearch turns search by meaning off.
func (c *Client) DeleteAgentContextSemanticSearch(ctx context.Context, name string) error {
	return c.do(ctx, http.MethodDelete, agentContextPath(name, "semantic-search"), nil, nil)
}

// GetAgentContextUsage reports how the runs of a package version used its
// files. Version 0 is the live one; days 0 is as long as runs are kept.
func (c *Client) GetAgentContextUsage(ctx context.Context, name string, version, days int) (AgentContextUsage, error) {
	q := url.Values{}
	if version > 0 {
		q.Set("version", strconv.Itoa(version))
	}
	if days > 0 {
		q.Set("days", strconv.Itoa(days))
	}
	path := agentContextPath(name, "usage")
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentContextUsage
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// SuggestAgentContextFixes asks a model for fixes to a package's live
// version, or with DryRun only for what that would cost.
func (c *Client) SuggestAgentContextFixes(ctx context.Context, name string, req AgentContextSuggestionRequest) (AgentContextSuggestion, error) {
	var out AgentContextSuggestion
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "suggestions"), req, &out)
}

// PreviewAgentContextFixes answers what SuggestAgentContextFixes would read
// and the most it should cost. It starts nothing.
func (c *Client) PreviewAgentContextFixes(ctx context.Context, name string, req AgentContextSuggestionRequest) (AgentContextSuggestion, error) {
	var out AgentContextSuggestion
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "suggestions", "preview"), req, &out)
}

// GetAgentContextSuggestion returns a request for fixes and its proposals.
func (c *Client) GetAgentContextSuggestion(ctx context.Context, name, id string) (AgentContextSuggestion, error) {
	var out AgentContextSuggestion
	return out, c.do(ctx, http.MethodGet, agentContextPath(name, "suggestions", url.PathEscape(id)), nil, &out)
}

// RedraftAgentContextProposal drafts a proposal's correction again on the
// version that is live now. The answer is a new proposal.
func (c *Client) RedraftAgentContextProposal(ctx context.Context, name, id string) (AgentContextProposal, error) {
	var out AgentContextProposal
	return out, c.do(ctx, http.MethodPost, agentContextPath(name, "proposals", url.PathEscape(id), "redraft"), nil, &out)
}
