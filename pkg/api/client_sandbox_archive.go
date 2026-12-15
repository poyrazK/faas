package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// SandboxArchiveLink grants public-URL access to one immutable, private
// archive until ExpiresAt. Bytes and SHA256 describe the compressed body.
type SandboxArchiveLink struct {
	SnapshotID string    `json:"snapshot_id"`
	URL        string    `json:"url"`
	Bytes      int64     `json:"bytes"`
	SHA256     string    `json:"sha256"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// ImportSandboxWorkspace installs an archive at a new workspace directory.
func (c *Client) ImportSandboxWorkspace(ctx context.Context, id, token, directory string, archive io.Reader) (HydrateSandboxWorkspaceResponse, error) {
	var out HydrateSandboxWorkspaceResponse
	client := *c
	client.http = c.uploadHTTP()
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/workspace:import",
		url.Values{"path": {directory}}, archive, "application/gzip")
	if err != nil {
		return out, err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := readBoundedResponse(res, maxResponseBodyBytes)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(body, &out)
	return out, err
}

// SandboxWorkspacePersistTimeout includes time for the VM to finish the
// archive and for the gateway to return its receipt.
func SandboxWorkspacePersistTimeout() time.Duration {
	return time.Duration(SandboxPersistTimeoutSec+15) * time.Second
}

var sandboxWorkspacePersistTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxWorkspacePersistTimeout())
})

// PersistSandboxWorkspace prepares an immutable archive of a directory.
func (c *Client) PersistSandboxWorkspace(ctx context.Context, id, token, directory string) (PersistSandboxWorkspaceResponse, error) {
	return c.persistSandboxWorkspace(ctx, id, token, directory, nil)
}

// SandboxJobArchiveAttemptHeader correlates an internal worker's archive
// request with its durable checkpoint. Older gateways ignore it.
const SandboxJobArchiveAttemptHeader = "X-Gregale-Sandbox-Archive-Attempt"

// PersistSandboxJobArchive saves a workspace directory for a job attempt.
func (c *Client) PersistSandboxJobArchive(ctx context.Context, id, token, directory, attempt string) (PersistSandboxWorkspaceResponse, error) {
	if attempt == "" {
		return c.PersistSandboxWorkspace(ctx, id, token, directory)
	}
	headers := http.Header{SandboxJobArchiveAttemptHeader: {attempt}}
	return c.persistSandboxWorkspace(ctx, id, token, directory, headers)
}

func (c *Client) persistSandboxWorkspace(ctx context.Context, id, token, directory string, headers http.Header) (PersistSandboxWorkspaceResponse, error) {
	var out PersistSandboxWorkspaceResponse
	if token == "" {
		return out, errors.New("api: sandbox session token is required")
	}
	client := *c
	client.http = c.uploadHTTP()
	session := client.sandboxSessionWithTimeout(token, SandboxWorkspacePersistTimeout(), sandboxWorkspacePersistTransport)
	err := session.doWithClientAndHeadersAndIdempotencyKeyPolicy(ctx, session.http, http.MethodPost, sandboxDataPath(id, "/workspace:persist", nil),
		PersistSandboxWorkspaceRequest{Path: directory}, &out, "", headers, false)
	return out, err
}

func (c *Client) CreateSandboxArchiveLink(ctx context.Context, snapshotID string) (SandboxArchiveLink, error) {
	var out SandboxArchiveLink
	err := c.do(ctx, http.MethodPost, sandboxSnapshotPath(snapshotID)+"/archive-link", nil, &out)
	return out, err
}

func (c *Client) DeleteSandboxSnapshot(ctx context.Context, snapshotID string) error {
	return c.do(ctx, http.MethodDelete, sandboxSnapshotPath(snapshotID), nil, nil)
}

// SandboxArchiveDownloadMaxTimeout leaves room for the public edge to finish
// forwarding a download after the API's transfer budget ends.
const SandboxArchiveDownloadMaxTimeout = CustomerRequestEnvelopeTimeout - 15*time.Second

// SandboxArchiveDownloadTimeout budgets a transfer at the gateway's minimum
// rate, up to the public request envelope. Clients can resume a larger transfer.
func SandboxArchiveDownloadTimeout(size int64) time.Duration {
	seconds := min(max(size, 0)/MinObjectGatewayTransferBytesPerSecond+1,
		int64(SandboxArchiveDownloadMaxTimeout/time.Second))
	return min(SandboxArchiveDownloadMaxTimeout, max(SandboxDataTimeout, 30*time.Second+time.Duration(seconds)*time.Second))
}

const (
	sandboxArchiveStalledRetries = 2
	// A caller may need several requests to finish a valid archive at the
	// rate used to size the public request budget. Retire the retry debt
	// only after meaningful progress so repeated short reads stay bounded.
	sandboxArchiveRetryProgress int64 = 64 << 20
)

// OpenSandboxArchive streams a snapshot from a signed link, resuming
// interrupted reads while progress continues. The caller closes the reader and
// verifies the whole receipt before publishing the archive.
func (c *Client) OpenSandboxArchive(ctx context.Context, link SandboxArchiveLink) (io.ReadCloser, error) {
	resp, err := c.openSandboxArchive(ctx, link, 0)
	if err != nil {
		return nil, err
	}
	if c.requestTimeoutExplicit || link.Bytes <= 0 || resp.Header.Get("Accept-Ranges") != "bytes" {
		return resp.Body, nil
	}
	resumeCtx, cancel := context.WithCancel(ctx)
	return &sandboxArchiveReader{ctx: resumeCtx, cancel: cancel, client: c, link: link, body: resp.Body, retries: sandboxArchiveStalledRetries}, nil
}

type sandboxArchiveReader struct {
	ctx    context.Context
	cancel context.CancelFunc
	client *Client
	link   SandboxArchiveLink

	mu          sync.Mutex // permits Close while a read is in flight
	body        io.ReadCloser
	offset      int64
	retryOffset int64
	retries     int
}

func (r *sandboxArchiveReader) Read(p []byte) (int, error) {
	for {
		r.mu.Lock()
		body := r.body
		r.mu.Unlock()
		if body == nil {
			return 0, http.ErrBodyReadAfterClose
		}
		n, err := body.Read(p)
		r.offset += int64(n)
		if err == io.EOF && r.offset < r.link.Bytes {
			err = io.ErrUnexpectedEOF
		}
		if r.offset-r.retryOffset >= sandboxArchiveRetryProgress {
			r.retryOffset = r.offset
			r.retries = sandboxArchiveStalledRetries
		}
		// The response body can report a transport-specific read error,
		// including a stream reset. Resume only the remaining bytes, with
		// the original receipt and the same bounded retry policy.
		if err == nil || r.retries == 0 || r.offset >= r.link.Bytes || r.ctx.Err() != nil {
			return n, err
		}
		if resumeErr := r.resume(body); resumeErr != nil {
			return n, errors.Join(err, resumeErr)
		}
		if n > 0 {
			return n, nil
		}
	}
}

func (r *sandboxArchiveReader) Close() error {
	r.cancel()
	r.mu.Lock()
	body := r.body
	r.body = nil
	r.mu.Unlock()
	if body == nil {
		return nil
	}
	return body.Close()
}

func (r *sandboxArchiveReader) resume(previous io.ReadCloser) error {
	r.mu.Lock()
	if r.body == nil {
		r.mu.Unlock()
		return http.ErrBodyReadAfterClose
	}
	// Close only needs to cancel the request while no stream is installed.
	r.body = http.NoBody
	r.mu.Unlock()
	_ = previous.Close()
	for r.retries > 0 {
		r.retries--
		err := r.openRemaining()
		if err == nil {
			return nil
		}
		if r.retries == 0 || r.ctx.Err() != nil || !TransientReadError(err) && !errors.Is(err, errArchiveDownloadTransport) {
			return err
		}
		now := time.Now()
		retryAt := RetryAfterAt(err, now)
		var problem *APIError
		if errors.As(err, &problem) && problem.Problem.Status == http.StatusTooManyRequests && retryAt.IsZero() {
			return err
		}
		delay := max(250*time.Millisecond, retryAt.Sub(now))
		if delay > maxReadRetryDelay {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return r.ctx.Err()
		case <-timer.C:
		}
	}
	return io.ErrUnexpectedEOF
}

func (r *sandboxArchiveReader) openRemaining() error {
	renewed := r.linkExpired()
	if renewed {
		if err := r.renewLink(); err != nil {
			return err
		}
	}
	response, err := r.client.openSandboxArchive(r.ctx, r.link, r.offset)
	var problem *APIError
	if !renewed && errors.As(err, &problem) && problem.Problem.Status == http.StatusNotFound && r.linkExpired() {
		// The signed URL was valid when the resume started but expired
		// before the server could authorize the request.
		if err := r.renewLink(); err != nil {
			return err
		}
		response, err = r.client.openSandboxArchive(r.ctx, r.link, r.offset)
	}
	if err != nil {
		return err
	}
	body := response.Body
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.body == nil {
		_ = body.Close()
		return http.ErrBodyReadAfterClose
	}
	r.body = body
	return nil
}

func (r *sandboxArchiveReader) linkExpired() bool {
	return r.client.token != "" && !r.link.ExpiresAt.IsZero() && !time.Now().Before(r.link.ExpiresAt)
}

func (r *sandboxArchiveReader) renewLink() error {
	link, err := r.client.CreateSandboxArchiveLink(r.ctx, r.link.SnapshotID)
	if err != nil {
		return err
	}
	if link.SnapshotID != r.link.SnapshotID || link.Bytes != r.link.Bytes || link.SHA256 != r.link.SHA256 {
		return errors.New("renewed sandbox archive link did not match the original receipt")
	}
	r.link = link
	return nil
}

// OpenSandboxArchiveFrom resumes a signed archive download at offset. The
// caller must verify the combined bytes against the original link's checksum.
func (c *Client) OpenSandboxArchiveFrom(ctx context.Context, link SandboxArchiveLink, offset int64) (io.ReadCloser, error) {
	if offset <= 0 || offset >= link.Bytes {
		return nil, errors.New("sandbox archive resume offset is outside the archive")
	}
	resp, err := c.openSandboxArchive(ctx, link, offset)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Keep transport failures distinguishable without exposing the signed URL
// that can appear in the underlying HTTP error.
var errArchiveDownloadTransport = errors.New("could not reach the sandbox archive download")

func (c *Client) openSandboxArchive(ctx context.Context, link SandboxArchiveLink, offset int64) (*http.Response, error) {
	u, err := ValidateSandboxArchiveLink(link)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+u.RequestURI(), nil)
	if err != nil {
		return nil, errors.New("invalid sandbox archive download URL")
	}
	// The link is the credential. Do not forward the account credential or
	// follow redirects that could send the link to another origin.
	wantStatus := http.StatusOK
	var wantRange string
	// A full range streams large archives directly from shared storage on
	// a cold cache. Older servers can still answer the first read with 200.
	if offset > 0 || link.Bytes > 64<<20 {
		interval := strconv.FormatInt(offset, 10) + "-" + strconv.FormatInt(link.Bytes-1, 10)
		wantStatus = http.StatusPartialContent
		wantRange = "bytes " + interval + "/" + strconv.FormatInt(link.Bytes, 10)
		req.Header.Set("Range", "bytes="+interval)
		req.Header.Set("If-Range", strconv.Quote(link.SHA256))
	}
	client := c.sandboxSessionWithTimeout("", SandboxArchiveDownloadTimeout(link.Bytes-offset), sandboxDataTransport)
	if c.requestTimeoutExplicit {
		client.http.Timeout = c.http.Timeout
		client.http.Transport = c.http.Transport
	}
	res, err := client.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errArchiveDownloadTransport
	}
	if offset == 0 && res.StatusCode == http.StatusOK {
		return res, nil
	}
	if offset > 0 && res.StatusCode == http.StatusOK ||
		res.StatusCode == http.StatusPartialContent && (res.Header.Get("Content-Range") != wantRange ||
			res.ContentLength != link.Bytes-offset) {
		_ = res.Body.Close()
		return nil, errors.New("sandbox archive server did not return the requested byte range")
	}
	if res.StatusCode != wantStatus {
		defer func() { _ = res.Body.Close() }()
		body, err := readBoundedResponse(res, maxResponseBodyBytes)
		if err != nil {
			if offset > 0 && transientReadProblem(res.StatusCode, "http_error") {
				return nil, apiErrorFromResponse(res, nil)
			}
			return nil, err
		}
		return nil, apiErrorFromResponse(res, body)
	}
	return res, nil
}

// ValidateSandboxArchiveLink verifies that the URL is relative to the API and
// grants only a download of the snapshot named in the receipt.
func ValidateSandboxArchiveLink(link SandboxArchiveLink) (*url.URL, error) {
	u, err := url.Parse(link.URL)
	if err != nil || link.SnapshotID == "" || u.IsAbs() || u.Host != "" || u.User != nil || u.Fragment != "" ||
		u.Path != sandboxSnapshotPath(link.SnapshotID)+"/archive" || u.Query().Get(SandboxFileLinkTokenParam) == "" {
		return nil, errors.New("invalid sandbox archive download URL")
	}
	return u, nil
}

func sandboxSnapshotPath(snapshotID string) string {
	return "/v1/sandbox-snapshots/" + url.PathEscape(snapshotID)
}
