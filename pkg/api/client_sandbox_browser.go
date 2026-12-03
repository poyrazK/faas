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
