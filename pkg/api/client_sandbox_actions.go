package api

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

// CreateSandboxAction records one browser action on a browser session
// (ADR-20261128180713 §3); GetSandboxAction reads its end.
func (c *Client) CreateSandboxAction(ctx context.Context, id string, req SandboxActionRequest) (SandboxActionAccepted, error) {
	var out SandboxActionAccepted
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(id)+"/actions", req, &out)
}

// GetSandboxAction reads one action, waiting up to wait (whole seconds, at
// most SandboxActionWaitMaxSec) for it to end. Keep wait below the
// client's timeout.
func (c *Client) GetSandboxAction(ctx context.Context, id string, seq int, wait time.Duration) (SandboxActionResult, error) {
	path := "/v1/sandboxes/" + url.PathEscape(id) + "/actions/" + strconv.Itoa(seq)
	if s := int(wait / time.Second); s > 0 {
		path += "?wait=" + strconv.Itoa(min(s, SandboxActionWaitMaxSec))
	}
	var out SandboxActionResult
	return out, c.do(ctx, "GET", path, nil, &out)
}

// SandboxActionScreenshot reads the JPEG an action kept.
func (c *Client) SandboxActionScreenshot(ctx context.Context, id string, seq int) ([]byte, error) {
	var out []byte
	return out, c.doBytes(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/actions/"+strconv.Itoa(seq)+"/screenshot", nil, &out)
}
