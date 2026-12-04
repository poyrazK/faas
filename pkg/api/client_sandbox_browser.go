package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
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

// ListOrgBrowserProfiles lists an organization's browser profiles by name
// (ADR-20261203195815 §3).
func (c *Client) ListOrgBrowserProfiles(ctx context.Context, org string) (SandboxBrowserProfileList, error) {
	var out SandboxBrowserProfileList
	return out, c.do(ctx, "GET", "/v1/orgs/"+url.PathEscape(org)+"/browser-profiles", nil, &out)
}

// CreateOrgBrowserProfile creates an organization's empty browser profile;
// owners and admins may.
func (c *Client) CreateOrgBrowserProfile(ctx context.Context, org, name string) (SandboxBrowserProfile, error) {
	var out SandboxBrowserProfile
	return out, c.do(ctx, "POST", "/v1/orgs/"+url.PathEscape(org)+"/browser-profiles", CreateBrowserProfileRequest{Name: name}, &out)
}

// DeleteOrgBrowserProfile deletes an organization's browser profile; it is
// refused while a live session holds it.
func (c *Client) DeleteOrgBrowserProfile(ctx context.Context, org, name string) error {
	return c.do(ctx, "DELETE", "/v1/orgs/"+url.PathEscape(org)+"/browser-profiles/"+url.PathEscape(name), nil, nil)
}

// ListDesktopProfiles lists the account's saved desktop profiles by name
// (ADR-20261124075005 amendment 10).
func (c *Client) ListDesktopProfiles(ctx context.Context) (SandboxDesktopProfileList, error) {
	var out SandboxDesktopProfileList
	return out, c.do(ctx, "GET", "/v1/desktop-profiles", nil, &out)
}

// DeleteDesktopProfile deletes a saved desktop profile; it is refused
// while a live session holds it.
func (c *Client) DeleteDesktopProfile(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/desktop-profiles/"+url.PathEscape(name), nil, nil)
}

// SandboxBrowserRecording reads a browser session's recording and its
// segments (ADR-20261201081510 §5).
func (c *Client) SandboxBrowserRecording(ctx context.Context, sandboxID string) (SandboxBrowserRecording, error) {
	var out SandboxBrowserRecording
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/recording", nil, &out)
}

// SandboxBrowserRecordingTimeline reads a recording's events in order.
func (c *Client) SandboxBrowserRecordingTimeline(ctx context.Context, sandboxID string) (SandboxBrowserRecordingTimeline, error) {
	var out SandboxBrowserRecordingTimeline
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/recording/timeline", nil, &out)
}

// DownloadSandboxBrowserRecordingSegment writes one stored segment, a
// tar.gz of its frames and events, to dst.
func (c *Client) DownloadSandboxBrowserRecordingSegment(ctx context.Context, sandboxID string, n int, dst io.Writer) (int64, error) {
	path := "/v1/sandboxes/" + url.PathEscape(sandboxID) + "/recording/segments/" + strconv.Itoa(n)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	cli := *c.http
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download recording segment: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		data, err := readBoundedResponse(resp, maxResponseBodyBytes)
		if err != nil {
			return 0, err
		}
		return 0, apiErrorFromResponse(resp, data)
	}
	if resp.ContentLength < 0 {
		return 0, fmt.Errorf("download recording segment: no content length")
	}
	got, err := io.Copy(dst, io.LimitReader(resp.Body, resp.ContentLength+1))
	if err != nil {
		return got, fmt.Errorf("download recording segment: %w", err)
	}
	if got != resp.ContentLength {
		return got, &ResponseTruncatedError{Expected: resp.ContentLength, Received: got}
	}
	return got, nil
}

// ListBrowserRecordings lists the account's recordings newest first;
// before is a page's next, empty for the first page.
func (c *Client) ListBrowserRecordings(ctx context.Context, before string) (SandboxBrowserRecordingList, error) {
	var out SandboxBrowserRecordingList
	path := "/v1/browser-recordings"
	if before != "" {
		path += "?before=" + url.QueryEscape(before)
	}
	return out, c.do(ctx, "GET", path, nil, &out)
}

// DeleteSandboxBrowserRecording deletes a session's recording.
func (c *Client) DeleteSandboxBrowserRecording(ctx context.Context, sandboxID string) error {
	return c.do(ctx, "DELETE", "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/recording", nil, nil)
}

// SandboxEgressProxyList is GET /v1/sandbox-egress-proxies.
type SandboxEgressProxyList struct {
	EgressProxies []SandboxEgressProxy `json:"egress_proxies"`
}

// CreateSandboxEgressProxy registers a customer egress proxy that web-mode
// sessions name (ADR-20261202083459 §1). req.AcceptAUP must be true.
func (c *Client) CreateSandboxEgressProxy(ctx context.Context, req CreateSandboxEgressProxyRequest) (SandboxEgressProxy, error) {
	var out SandboxEgressProxy
	return out, c.do(ctx, "POST", "/v1/sandbox-egress-proxies", req, &out)
}

// ListSandboxEgressProxies lists the account's egress proxies, without
// their URLs.
func (c *Client) ListSandboxEgressProxies(ctx context.Context) (SandboxEgressProxyList, error) {
	var out SandboxEgressProxyList
	return out, c.do(ctx, "GET", "/v1/sandbox-egress-proxies", nil, &out)
}

// DeleteSandboxEgressProxy deletes a proxy; it is refused while a session
// that has not ended names it.
func (c *Client) DeleteSandboxEgressProxy(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-egress-proxies/"+url.PathEscape(name), nil, nil)
}

// SandboxBrowserChallengeChannels lists the notification channels that get
// the account's sandbox browser CAPTCHA alerts (ADR-20261202083459 §3).
func (c *Client) SandboxBrowserChallengeChannels(ctx context.Context) (SandboxBrowserChallengeChannelsView, error) {
	var out SandboxBrowserChallengeChannelsView
	return out, c.do(ctx, "GET", "/v1/sandbox-browser-challenge-channels", nil, &out)
}

// SetSandboxBrowserChallengeChannels binds the named notification channels
// to CAPTCHA alerts, replacing the bound ones; none unbinds all.
func (c *Client) SetSandboxBrowserChallengeChannels(ctx context.Context, names []string) (SandboxBrowserChallengeChannelsView, error) {
	if names == nil {
		names = []string{}
	}
	var out SandboxBrowserChallengeChannelsView
	return out, c.do(ctx, "PUT", "/v1/sandbox-browser-challenge-channels", SandboxBrowserChallengeChannels{Channels: names}, &out)
}
