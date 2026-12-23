package api

import (
	"context"
	"net/url"
	"strconv"
)

// PublishSandboxTool publishes the session's disk as the next version of a
// sandbox tool (ADR-20261218142233); the version starts publishing.
func (c *Client) PublishSandboxTool(ctx context.Context, req PublishSandboxToolRequest) (PublishSandboxToolResponse, error) {
	var out PublishSandboxToolResponse
	return out, c.do(ctx, "POST", "/v1/sandbox-tools", req, &out)
}

// ListSandboxTools lists the account's sandbox tools.
func (c *Client) ListSandboxTools(ctx context.Context) (ListSandboxToolsResponse, error) {
	var out ListSandboxToolsResponse
	return out, c.do(ctx, "GET", "/v1/sandbox-tools", nil, &out)
}

// GetSandboxTool reads one tool and its versions, newest first.
func (c *Client) GetSandboxTool(ctx context.Context, name string) (SandboxTool, error) {
	var out SandboxTool
	return out, c.do(ctx, "GET", "/v1/sandbox-tools/"+url.PathEscape(name), nil, &out)
}

// GetSandboxToolVersion reads version n of a tool.
func (c *Client) GetSandboxToolVersion(ctx context.Context, name string, n int) (SandboxToolVersion, error) {
	var out SandboxToolVersion
	return out, c.do(ctx, "GET", "/v1/sandbox-tools/"+url.PathEscape(name)+"/versions/"+strconv.Itoa(n), nil, &out)
}

// SetSandboxToolPrice sets a version's per-call price for calls made from
// now on (req.Version 0: the newest ready one).
func (c *Client) SetSandboxToolPrice(ctx context.Context, name string, req SetSandboxToolPriceRequest) (SandboxToolVersion, error) {
	var out SandboxToolVersion
	return out, c.do(ctx, "PUT", "/v1/sandbox-tools/"+url.PathEscape(name)+"/price", req, &out)
}

// SetSandboxToolSpendCap caps what other accounts' calls of a tool may cost
// the owner in a month.
func (c *Client) SetSandboxToolSpendCap(ctx context.Context, name string, req SetSandboxToolSpendCapRequest) (SandboxTool, error) {
	var out SandboxTool
	return out, c.do(ctx, "PUT", "/v1/sandbox-tools/"+url.PathEscape(name)+"/spend-cap?"+req.Terms().Encode(), req, &out)
}

// DeleteSandboxToolSpendCap removes a tool's monthly cap.
func (c *Client) DeleteSandboxToolSpendCap(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-tools/"+url.PathEscape(name)+"/spend-cap", nil, nil)
}

const sandboxToolBillingPolicyPath = "/v1/sandbox-tool-statements/billing-policy"

// GetSandboxToolBillingPolicy reads the overdue rule and who it refuses.
func (c *Client) GetSandboxToolBillingPolicy(ctx context.Context) (SandboxToolBillingPolicy, error) {
	var out SandboxToolBillingPolicy
	return out, c.do(ctx, "GET", sandboxToolBillingPolicyPath, nil, &out)
}

// PutSandboxToolBillingPolicy sets the overdue rule.
func (c *Client) PutSandboxToolBillingPolicy(ctx context.Context, req PutSandboxToolBillingPolicyRequest) (SandboxToolBillingPolicy, error) {
	var out SandboxToolBillingPolicy
	return out, c.do(ctx, "PUT", sandboxToolBillingPolicyPath+"?"+req.Terms().Encode(), req, &out)
}

// DeleteSandboxToolBillingPolicy removes the overdue rule.
func (c *Client) DeleteSandboxToolBillingPolicy(ctx context.Context) error {
	return c.do(ctx, "DELETE", sandboxToolBillingPolicyPath, nil, nil)
}

// DeleteSandboxTool deletes a tool and all its versions.
func (c *Client) DeleteSandboxTool(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-tools/"+url.PathEscape(name), nil, nil)
}

// DeleteSandboxToolVersion deletes version n of a tool; the tool and its
// other versions stay.
func (c *Client) DeleteSandboxToolVersion(ctx context.Context, name string, n int) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-tools/"+url.PathEscape(name)+"/versions/"+strconv.Itoa(n), nil, nil)
}

// CallSandboxTool starts a call of tool name; key, when set, is sent as
// the Idempotency-Key. waitSec asks the server to answer once the call is
// done or after that many seconds (at most SandboxToolCallWaitMaxSec).
func (c *Client) CallSandboxTool(ctx context.Context, name string, req CallSandboxToolRequest, key string, waitSec int) (SandboxToolCall, error) {
	var out SandboxToolCall
	target := "/v1/sandbox-tools/" + url.PathEscape(name) + "/calls"
	if waitSec > 0 {
		target += "?wait=" + strconv.Itoa(waitSec)
	}
	return out, c.doWithIdempotencyKey(ctx, "POST", target, req, &out, key)
}

// GetSandboxToolCall reads call id of tool name, waiting up to waitSec
// seconds for it to finish.
func (c *Client) GetSandboxToolCall(ctx context.Context, name, id string, waitSec int) (SandboxToolCall, error) {
	var out SandboxToolCall
	target := "/v1/sandbox-tools/" + url.PathEscape(name) + "/calls/" + url.PathEscape(id)
	if waitSec > 0 {
		target += "?wait=" + strconv.Itoa(waitSec)
	}
	return out, c.do(ctx, "GET", target, nil, &out)
}

// ListSandboxToolCalls lists the calls of the account's own tool name,
// newest first.
func (c *Client) ListSandboxToolCalls(ctx context.Context, name string, q ListSandboxToolCallsQuery) (ListSandboxToolCallsResponse, error) {
	var out ListSandboxToolCallsResponse
	v := url.Values{}
	for key, value := range map[string]string{"caller": q.Caller, "state": q.State, "cursor": q.Cursor} {
		if value != "" {
			v.Set(key, value)
		}
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	target := "/v1/sandbox-tools/" + url.PathEscape(name) + "/calls"
	if len(v) > 0 {
		target += "?" + v.Encode()
	}
	return out, c.do(ctx, "GET", target, nil, &out)
}

// GrantSandboxTool grants tool name to another account or org.
func (c *Client) GrantSandboxTool(ctx context.Context, name string, req GrantSandboxToolRequest) (SandboxToolGrant, error) {
	var out SandboxToolGrant
	return out, c.do(ctx, "POST", "/v1/sandbox-tools/"+url.PathEscape(name)+"/grants?"+req.Terms().Encode(), req, &out)
}

// ListSandboxToolGrants lists tool name's live grants.
func (c *Client) ListSandboxToolGrants(ctx context.Context, name string) (ListSandboxToolGrantsResponse, error) {
	var out ListSandboxToolGrantsResponse
	return out, c.do(ctx, "GET", "/v1/sandbox-tools/"+url.PathEscape(name)+"/grants", nil, &out)
}

// RevokeSandboxToolGrant revokes one grant of tool name.
func (c *Client) RevokeSandboxToolGrant(ctx context.Context, name, id string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-tools/"+url.PathEscape(name)+"/grants/"+url.PathEscape(id), nil, nil)
}

// ListGrantedSandboxTools lists other accounts' tools granted to the
// caller.
func (c *Client) ListGrantedSandboxTools(ctx context.Context) (ListGrantedSandboxToolsResponse, error) {
	var out ListGrantedSandboxToolsResponse
	return out, c.do(ctx, "GET", "/v1/sandbox-tools-granted", nil, &out)
}

// ListSandboxToolStatements lists one month's (YYYY-MM; "" the current one)
// sandbox tool statements.
func (c *Client) ListSandboxToolStatements(ctx context.Context, period string) (ListSandboxToolStatementsResponse, error) {
	var out ListSandboxToolStatementsResponse
	target := "/v1/sandbox-tool-statements"
	if period != "" {
		target += "?period=" + url.QueryEscape(period)
	}
	return out, c.do(ctx, "GET", target, nil, &out)
}

// FinalizeSandboxToolStatements freezes a month's statements.
func (c *Client) FinalizeSandboxToolStatements(ctx context.Context, period string) (ListSandboxToolStatementsResponse, error) {
	var out ListSandboxToolStatementsResponse
	return out, c.do(ctx, "POST", "/v1/sandbox-tool-statements/finalize", FinalizeSandboxToolStatementsRequest{Period: period}, &out)
}

// InvoiceSandboxToolStatement exports a finalized statement to the
// account's billing provider.
func (c *Client) InvoiceSandboxToolStatement(ctx context.Context, id string, req InvoiceSandboxToolStatementRequest) (SandboxToolStatement, error) {
	var out SandboxToolStatement
	return out, c.do(ctx, "POST", "/v1/sandbox-tool-statements/"+url.PathEscape(id)+"/invoice", req, &out)
}
