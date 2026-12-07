package api

import (
	"context"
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
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
				r == '-' || r == '_' || r == '.')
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
