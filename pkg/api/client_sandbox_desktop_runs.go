package api

// Hosted computer-use runs (ADR-20261215080439 §1).

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// StartSandboxDesktopRun starts a run on a desktop session; the answer is
// the queued run.
func (c *Client) StartSandboxDesktopRun(ctx context.Context, sandboxID string, req SandboxDesktopRunRequest) (SandboxDesktopRun, error) {
	var out SandboxDesktopRun
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/runs", req, &out)
}

// StartSandboxDesktopOneCallRun opens a desktop session with a run, which
// closes it when it ends (ADR-20261215080439 amendment 7); the answer is the
// queued run. Read and cancel it by its SandboxID.
func (c *Client) StartSandboxDesktopOneCallRun(ctx context.Context, req SandboxDesktopOneCallRunRequest) (SandboxDesktopRun, error) {
	var out SandboxDesktopRun
	return out, c.do(ctx, "POST", "/v1/desktop-runs", req, &out)
}

// StartSandboxBrowserRun opens a browser session with a run, which closes it
// when it ends (ADR-20261223230500 §6); the answer is the queued run. Read
// and cancel it by its SandboxID, as a desktop run.
func (c *Client) StartSandboxBrowserRun(ctx context.Context, req SandboxBrowserRunRequest) (SandboxDesktopRun, error) {
	var out SandboxDesktopRun
	return out, c.do(ctx, "POST", "/v1/browser-runs", req, &out)
}

// GetSandboxDesktopRun reads a run. With wait it waits up to that long
// (whole seconds, at most SandboxActionWaitMaxSec) for its state to leave
// since; steps adds the trace. Keep wait below the client's timeout.
func (c *Client) GetSandboxDesktopRun(ctx context.Context, sandboxID, runID, since string, wait time.Duration,
	steps bool) (SandboxDesktopRun, error) {
	q := url.Values{}
	if s := int(wait / time.Second); s > 0 {
		q.Set("wait", strconv.Itoa(min(s, SandboxActionWaitMaxSec)))
		if since != "" {
			q.Set("state", since)
		}
	}
	if steps {
		q.Set("steps", "1")
	}
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/runs/" + url.PathEscape(runID)
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out SandboxDesktopRun
	return out, c.do(ctx, "GET", path, nil, &out)
}

// ListSandboxDesktopRuns lists a session's runs, newest first.
func (c *Client) ListSandboxDesktopRuns(ctx context.Context, sandboxID string) (SandboxDesktopRunList, error) {
	var out SandboxDesktopRunList
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/runs", nil, &out)
}

// SandboxRunQuery selects a page of an account's runs.
type SandboxRunQuery struct {
	State, Before string
	Limit         int
}

func (q SandboxRunQuery) encode() string {
	v := url.Values{}
	if q.State != "" {
		v.Set("state", q.State)
	}
	if q.Before != "" {
		v.Set("before", q.Before)
	}
	if q.Limit > 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// ListAccountDesktopRuns lists the account's desktop runs in every session.
func (c *Client) ListAccountDesktopRuns(ctx context.Context, q SandboxRunQuery) (SandboxRunList, error) {
	var out SandboxRunList
	return out, c.do(ctx, "GET", "/v1/desktop-runs"+q.encode(), nil, &out)
}

// ListAccountBrowserRuns lists the account's browser runs in every session.
func (c *Client) ListAccountBrowserRuns(ctx context.Context, q SandboxRunQuery) (SandboxRunList, error) {
	var out SandboxRunList
	return out, c.do(ctx, "GET", "/v1/browser-runs"+q.encode(), nil, &out)
}

// CancelSandboxDesktopRun ends an active run.
func (c *Client) CancelSandboxDesktopRun(ctx context.Context, sandboxID, runID string) (SandboxDesktopRun, error) {
	var out SandboxDesktopRun
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/runs/"+url.PathEscape(runID)+"/cancel", nil, &out)
}
