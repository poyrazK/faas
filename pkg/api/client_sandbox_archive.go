package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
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
	defer res.Body.Close()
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
	var out PersistSandboxWorkspaceResponse
	if token == "" {
		return out, errors.New("api: sandbox session token is required")
	}
	client := *c
	client.http = c.uploadHTTP()
	session := client.sandboxSessionWithTimeout(token, SandboxWorkspacePersistTimeout(), sandboxWorkspacePersistTransport)
	err := session.doWithoutIdempotencyKey(ctx, http.MethodPost, sandboxDataPath(id, "/workspace:persist", nil),
		PersistSandboxWorkspaceRequest{Path: directory}, &out)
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

// OpenSandboxArchive streams a snapshot from a signed link. The caller
// closes the returned reader and verifies the receipt before publishing it.
func (c *Client) OpenSandboxArchive(ctx context.Context, link SandboxArchiveLink) (io.ReadCloser, error) {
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
	client := c.sandboxSession("")
	res, err := client.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("could not reach the sandbox archive download")
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		body, err := readBoundedResponse(res, maxResponseBodyBytes)
		if err != nil {
			return nil, err
		}
		return nil, apiErrorFromResponse(res, body)
	}
	return res.Body, nil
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
