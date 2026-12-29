package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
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

// DownloadSandboxActionPDF streams the PDF a pdf action kept into dst
// (ADR-20261208072512 §3) and answers its size. A PDF is larger than the
// client's response cap, so it is not read through doBytes.
func (c *Client) DownloadSandboxActionPDF(ctx context.Context, id string, seq int, dst io.Writer) (int64, error) {
	return c.downloadSandboxFile(ctx, "/v1/sandboxes/"+url.PathEscape(id)+"/actions/"+strconv.Itoa(seq)+"/pdf",
		int64(SandboxBrowserPDFMaxBytes), "sandbox pdf", dst)
}

// DownloadSandboxDesktopRunFile streams a file a one-call desktop run left
// into dst (ADR-20261215080439 amendment 8) and answers its size.
func (c *Client) DownloadSandboxDesktopRunFile(ctx context.Context, sandboxID, runID string, f SandboxDesktopRunFile, dst io.Writer) (int64, error) {
	parts := strings.Split(f.Name, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return c.downloadSandboxFile(ctx, "/v1/sandboxes/"+url.PathEscape(sandboxID)+"/runs/"+url.PathEscape(runID)+"/files/"+strings.Join(parts, "/"),
		f.Size, "run file", dst)
}

// downloadSandboxFile streams a file of at most maxBytes; what names it in
// errors.
func (c *Client) downloadSandboxFile(ctx context.Context, path string, maxBytes int64, what string, dst io.Writer) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return 0, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	// The client's ordinary timeout covers reading the body too, which a large
	// file on a slow connection outlasts.
	cli := c.operationHTTP(SandboxArchiveDownloadTimeout(maxBytes))
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cli.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download %s: %w", what, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		data, err := readBoundedResponse(resp, maxResponseBodyBytes)
		if err != nil {
			return 0, err
		}
		return 0, apiErrorFromResponse(resp, data)
	}
	if resp.ContentLength < 0 || resp.ContentLength > maxBytes {
		return 0, fmt.Errorf("download %s: the file has an invalid content length", what)
	}
	n, err := io.Copy(dst, io.LimitReader(resp.Body, resp.ContentLength+1))
	if err != nil {
		return n, fmt.Errorf("download %s: %w", what, err)
	}
	if n != resp.ContentLength {
		return n, &ResponseTruncatedError{Expected: resp.ContentLength, Received: n}
	}
	return n, nil
}
