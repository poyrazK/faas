package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// SandboxCheckoutTimeout covers fetching and staging one connected checkout.
const SandboxCheckoutTimeout = 60 * time.Second

// SandboxCheckoutRequest selects a repository from the account's connected
// GitHub installations. An omitted ref selects the repository's default branch.
type SandboxCheckoutRequest struct {
	Repository     string `json:"repository" jsonschema:"Connected GitHub repository as owner/name"`
	Ref            string `json:"ref,omitempty" jsonschema:"Branch, tag or commit. Defaults to the repository default branch"`
	InstallationID int64  `json:"installation_id,omitempty" jsonschema:"GitHub App installation ID when more than one installation can read the repository"`
}

// Validate checks fields callers can check without a GitHub connection.
func (r SandboxCheckoutRequest) Validate() *Problem {
	owner, name, ok := strings.Cut(r.Repository, "/")
	if !ok || !validSandboxRepositorySegment(owner) || !validSandboxRepositorySegment(name) {
		return ErrValidation("repository must be a GitHub repository as owner/name")
	}
	if len(r.Ref) > 200 || strings.ContainsFunc(r.Ref, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) {
		return ErrValidation("ref must name a GitHub branch, tag or commit")
	}
	if r.InstallationID < 0 {
		return ErrValidation("installation_id must be a positive GitHub installation ID or omitted")
	}
	return nil
}

func validSandboxRepositorySegment(s string) bool {
	return s != "" && s != "." && s != ".." && len(s) <= 100 &&
		strings.IndexFunc(s, func(r rune) bool {
			return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') &&
				r != '-' && r != '_' && r != '.'
		}) == -1
}

// SandboxCheckout reports the GitHub source tree materialized in the
// workspace. The archive carries source files and no Git object history.
type SandboxCheckout struct {
	SandboxID  string `json:"sandbox_id"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	CommitSHA  string `json:"commit_sha"`
	Workdir    string `json:"workdir"`
}

// CheckoutSandbox imports a connected repository into a ready sandbox.
func (c *Client) CheckoutSandbox(ctx context.Context, id string, req SandboxCheckoutRequest) (SandboxCheckout, error) {
	return c.checkoutSandboxWithKey(ctx, id, req, "")
}

func (c *Client) checkoutSandboxWithKey(ctx context.Context, id string, req SandboxCheckoutRequest, key string) (SandboxCheckout, error) {
	client := *c
	client.http = c.uploadHTTP()
	session := client.sandboxSession(c.token)
	if c.requestTimeoutExplicit {
		// Preserve the explicit budget and transport while refusing redirects.
		session.http.Timeout = client.http.Timeout
		session.http.Transport = client.http.Transport
	}
	var out SandboxCheckout
	err := session.doWithIdempotencyKey(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/checkout", req, &out, key)
	return out, err
}

// ManifestSandboxFiles reads a workspace directory's sync manifest
// (ADR-20261218140941), handing each entry line to onEntry. It fails when
// the answer ends without its closing line, so a cut-short manifest is never
// taken for a complete one.
func (c *Client) ManifestSandboxFiles(ctx context.Context, id, token string, req SandboxManifestRequest, onEntry func(SandboxManifestLine) error) (SandboxManifestEnd, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return SandboxManifestEnd{}, err
	}
	client := *c
	client.http = c.uploadHTTP()
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/files:manifest", nil, bytes.NewReader(body), "application/json")
	if err != nil {
		return SandboxManifestEnd{}, err
	}
	defer func() { _ = res.Body.Close() }()
	dec := json.NewDecoder(res.Body)
	for {
		var line SandboxManifestLine
		if err := dec.Decode(&line); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return SandboxManifestEnd{}, fmt.Errorf("read the sandbox manifest: %w", err)
		}
		if line.End != nil {
			return *line.End, nil
		}
		if err := onEntry(line); err != nil {
			return SandboxManifestEnd{}, err
		}
	}
}

// SyncSandboxFiles sends a workspace sync's apply stream (pkg/wsync) to a
// workspace directory. Conflicts answer an *APIError whose problem is
// sandbox_sync_conflict with SyncConflicts set; then nothing was changed.
func (c *Client) SyncSandboxFiles(ctx context.Context, id, token, path string, stream io.Reader) (SandboxSyncResult, error) {
	client := *c
	client.http = c.uploadHTTP()
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/files:sync", url.Values{"path": {path}}, stream, "application/gzip")
	if err != nil {
		return SandboxSyncResult{}, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := readBoundedResponse(res, maxResponseBodyBytes)
	if err != nil {
		return SandboxSyncResult{}, err
	}
	var out SandboxSyncResult
	if err := json.Unmarshal(data, &out); err != nil {
		return SandboxSyncResult{}, fmt.Errorf("read the sandbox sync result: %w", err)
	}
	return out, nil
}

// FetchSandboxFiles streams the current contents of paths, relative to a
// workspace directory, as a workspace sync apply stream (pkg/wsync). The
// caller closes the reader.
func (c *Client) FetchSandboxFiles(ctx context.Context, id, token, path string, paths []string, chunked bool) (io.ReadCloser, error) {
	client := *c
	client.http = c.uploadHTTP()
	list := strings.Join(paths, "\n") + "\n"
	q := url.Values{"path": {path}}
	if chunked {
		q.Set("chunked", "true")
	}
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/files:fetch", q,
		strings.NewReader(list), "text/plain")
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// SandboxChunksMissing returns which of hashes the sandbox lacks, after it
// indexes the chunks of sources (files under path a push replaces).
func (c *Client) SandboxChunksMissing(ctx context.Context, id, token, path string, hashes, sources []string) ([]string, error) {
	body, err := json.Marshal(map[string][]string{"hashes": hashes, "sources": sources})
	if err != nil {
		return nil, err
	}
	res, err := c.sandboxRaw(ctx, id, token, http.MethodPost, "/files:chunks-missing", url.Values{"path": {path}}, bytes.NewReader(body), "application/json")
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	data, err := readBoundedResponse(res, maxResponseBodyBytes)
	if err != nil {
		return nil, err
	}
	var out struct {
		Missing []string `json:"missing"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("read the missing chunks: %w", err)
	}
	return out.Missing, nil
}

// PutSandboxChunks uploads chunks (pkg/wsync.WriteChunks) to the sandbox's
// chunk store; each request that succeeds is kept, so an interrupted
// transfer resumes from it.
func (c *Client) PutSandboxChunks(ctx context.Context, id, token, path string, chunks io.Reader) error {
	client := *c
	client.http = c.uploadHTTP()
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/files:chunks-put", url.Values{"path": {path}}, chunks, "application/gzip")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, err = readBoundedResponse(res, maxResponseBodyBytes)
	return err
}

// GetSandboxChunks streams chunks by hash (pkg/wsync.ReadChunks reads
// them). The caller closes the reader.
func (c *Client) GetSandboxChunks(ctx context.Context, id, token, path string, hashes []string) (io.ReadCloser, error) {
	client := *c
	client.http = c.uploadHTTP()
	res, err := client.sandboxRaw(ctx, id, token, http.MethodPost, "/files:chunks-get", url.Values{"path": {path}},
		strings.NewReader(strings.Join(hashes, "\n")+"\n"), "text/plain")
	if err != nil {
		return nil, err
	}
	return res.Body, nil
}

// HydrateSandboxWorkspace uploads a gzip tar archive directly to a sandbox
// with its short-lived session token.
func (c *Client) HydrateSandboxWorkspace(ctx context.Context, id, token, path string, archive io.Reader) error {
	res, err := c.sandboxRaw(ctx, id, token, http.MethodPost, "/workspace:hydrate",
		url.Values{"path": {path}}, archive, "application/gzip")
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	_, err = readBoundedResponse(res, maxResponseBodyBytes)
	return err
}
