package api

import (
	"context"
	"net/url"
)

// OpenSandboxLive opens a browser session's live view (ADR-20261128180713
// §1); with control the person may take over the browser.
func (c *Client) OpenSandboxLive(ctx context.Context, sandboxID string, control bool) (SandboxLive, error) {
	var out SandboxLive
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/live", SandboxLiveRequest{Control: control}, &out)
}

// ListBrowserProfiles lists the account's saved browser profiles by name
// (ADR-20261128180713 §2).
func (c *Client) ListBrowserProfiles(ctx context.Context) (SandboxBrowserProfileList, error) {
	var out SandboxBrowserProfileList
	return out, c.do(ctx, "GET", "/v1/browser-profiles", nil, &out)
}

// DeleteBrowserProfile deletes a saved browser profile; it is refused
// while a live session holds it.
func (c *Client) DeleteBrowserProfile(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/browser-profiles/"+url.PathEscape(name), nil, nil)
}
