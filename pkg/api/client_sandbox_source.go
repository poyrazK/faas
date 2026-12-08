package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// SandboxSourceUploadTimeout bounds an upload of a local workspace archive.
const SandboxSourceUploadTimeout = 5 * time.Minute

var sandboxSourceUploadTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxSourceUploadTimeout)
})

// SandboxSourceSHA256Header carries the lowercase SHA-256 of the compressed
// source bytes. The server verifies it before publishing a snapshot.
const SandboxSourceSHA256Header = "X-Content-SHA256"

// LookupSandboxSource finds a ready source snapshot for the exact compressed
// size and digest. A missing snapshot or an older API returns found=false.
func (c *Client) LookupSandboxSource(ctx context.Context, size int64, digest string) (snapshot SandboxSnapshot, found bool, err error) {
	query := url.Values{"bytes": {strconv.FormatInt(size, 10)}, "sha256": {digest}}
	err = c.do(ctx, http.MethodGet, "/v1/sandbox-snapshots/source/lookup?"+query.Encode(), nil, &snapshot)
	var problem *APIError
	if errors.As(err, &problem) && (problem.Problem.Status == http.StatusNotFound || problem.Problem.Status == http.StatusMethodNotAllowed) {
		return SandboxSnapshot{}, false, nil
	}
	return snapshot, err == nil, err
}

// UploadSandboxSource saves a validated tar.gz as a private workspace
// snapshot. Size and digest describe the exact compressed request body.
func (c *Client) UploadSandboxSource(ctx context.Context, body io.Reader, size int64, digest string) (SandboxSnapshot, error) {
	var snapshot SandboxSnapshot
	if body == nil || size <= 0 {
		return snapshot, errors.New("a sandbox source archive requires a positive content length")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/sandbox-snapshots/source", body)
	if err != nil {
		return snapshot, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")
	req.Header.Set(SandboxSourceSHA256Header, digest)
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	client := c.uploadHTTP()
	if c.deployHTTP == nil && !c.requestTimeoutExplicit && client.Timeout == DefaultClientTimeout {
		client = c.sandboxSessionWithTimeout(c.token, SandboxSourceUploadTimeout, sandboxSourceUploadTransport).http
	}
	httpClient := *client
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	err = c.doReq(&httpClient, req, &snapshot)
	return snapshot, err
}
