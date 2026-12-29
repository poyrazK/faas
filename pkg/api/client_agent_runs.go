package api

import (
	"context"
	"net/url"
	"strconv"
)

// AgentRunQuery narrows a list of runs. Its zero value lists every run.
type AgentRunQuery struct {
	Agent  string
	State  string
	Tenant string
	// ScoreBelow keeps runs that have a score under it, of the name Score
	// when that is set.
	ScoreBelow *float64
	Score      string
	// Before continues after a page: its next_before.
	Before string
	// Limit is the page size, or 0 for the server's.
	Limit int
}

// QueryAgentRuns reads a page of the account's runs, newest first.
func (c *Client) QueryAgentRuns(ctx context.Context, query AgentRunQuery) (AgentRunList, error) {
	q := url.Values{}
	for name, value := range map[string]string{"agent": query.Agent, "state": query.State, "tenant": query.Tenant, "score": query.Score, "before": query.Before} {
		if value != "" {
			q.Set(name, value)
		}
	}
	if query.ScoreBelow != nil {
		q.Set("score_below", strconv.FormatFloat(*query.ScoreBelow, 'g', -1, 64))
	}
	if query.Limit > 0 {
		q.Set("limit", strconv.Itoa(query.Limit))
	}
	path := "/v1/agent-runs"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out AgentRunList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// CreateAgentRun starts a run of an agent. A request with a dedupe key
// already used returns the run that holds it.
func (c *Client) CreateAgentRun(ctx context.Context, agent string, req CreateAgentRunRequest) (AgentRun, error) {
	var out AgentRun
	return out, c.do(ctx, "POST", "/v1/agents/"+url.PathEscape(agent)+"/runs", req, &out)
}

// ListAgentRunEvents reads a page of a run's timeline after an event.
func (c *Client) ListAgentRunEvents(ctx context.Context, id string, after int64) (AgentRunEventList, error) {
	var out AgentRunEventList
	path := "/v1/agent-runs/" + url.PathEscape(id) + "/events?limit=" + strconv.Itoa(AgentListPageMax) + "&after=" + strconv.FormatInt(after, 10)
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetAgentRunEventContent reads what one event of a run read and wrote, when
// the run's version records content.
func (c *Client) GetAgentRunEventContent(ctx context.Context, id string, seq int64) (AgentRunEventContent, error) {
	var out AgentRunEventContent
	path := "/v1/agent-runs/" + url.PathEscape(id) + "/events/" + strconv.FormatInt(seq, 10) + "/content"
	return out, c.do(ctx, "GET", path, nil, &out)
}

// Agent run approvals (ADR-20261027090016 amendment 2): a run's call to a
// tool in approve mode waits until the seller decides it.

// ListAgentRunApprovals lists a run's approvals, oldest first.
func (c *Client) ListAgentRunApprovals(ctx context.Context, runID string) (AgentRunApprovalList, error) {
	var out AgentRunApprovalList
	return out, c.do(ctx, "GET", "/v1/agent-runs/"+url.PathEscape(runID)+"/approvals", nil, &out)
}

// ListAgentRunToolCalls lists a run's calls of the tools the account's own
// code runs, oldest first (ADR-20261227160000 §2).
func (c *Client) ListAgentRunToolCalls(ctx context.Context, runID string) (AgentRunCallerCallList, error) {
	var out AgentRunCallerCallList
	return out, c.do(ctx, "GET", "/v1/agent-runs/"+url.PathEscape(runID)+"/tool-calls", nil, &out)
}

// ListWaitingAgentToolCalls lists the account's calls that wait for an answer.
func (c *Client) ListWaitingAgentToolCalls(ctx context.Context) (AgentRunCallerCallList, error) {
	var out AgentRunCallerCallList
	return out, c.do(ctx, "GET", "/v1/agent-tool-calls", nil, &out)
}

// AnswerAgentRunToolCall answers a waiting call. One that has an answer, or
// that nothing waits for, returns 409 CodeAgentRunToolCallClosed.
func (c *Client) AnswerAgentRunToolCall(ctx context.Context, runID, callID string, req AnswerAgentRunCallerCallRequest) (AgentRunCallerCall, error) {
	var out AgentRunCallerCall
	return out, c.do(ctx, "POST", "/v1/agent-runs/"+url.PathEscape(runID)+"/tool-calls/"+url.PathEscape(callID), req, &out)
}

// DecideAgentRunApproval approves or denies one pending approval of a run.
// An approval already decided or expired answers 409
// CodeAgentRunApprovalClosed.
func (c *Client) DecideAgentRunApproval(ctx context.Context, runID, approvalID string, req DecideAgentRunApprovalRequest) (AgentRunApproval, error) {
	var out AgentRunApproval
	return out, c.do(ctx, "POST", "/v1/agent-runs/"+url.PathEscape(runID)+"/approvals/"+url.PathEscape(approvalID), req, &out)
}
