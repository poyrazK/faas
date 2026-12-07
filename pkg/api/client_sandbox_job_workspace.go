package api

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// SandboxJobWorkspaceSource names a directory in an existing account sandbox.
type SandboxJobWorkspaceSource struct {
	SandboxID string `json:"sandbox_id" jsonschema:"ID of the sandbox containing the edited workspace"`
	Workdir   string `json:"workdir" jsonschema:"Directory to capture, relative to or inside /workspace"`
}

type SandboxJobWorkspaceRerunRequest struct {
	SandboxJobWorkspaceSource
	Secrets []SandboxJobSecretRef `json:"secrets,omitempty" jsonschema:"Explicit secret references for this job"`
}

// Normalize validates and canonicalizes the source for replay comparisons.
func (r *SandboxJobWorkspaceRerunRequest) Normalize() *Problem {
	id, err := uuid.Parse(r.SandboxID)
	if err != nil {
		return ErrValidation("sandbox_id must be a sandbox session ID")
	}
	dir := r.Workdir
	if dir == "" || len(dir) > 4096 || !utf8.ValidString(dir) || strings.ContainsRune(dir, '\\') || strings.ContainsFunc(dir, unicode.IsControl) {
		return ErrValidation("workdir must name a directory inside /workspace")
	}
	dir = path.Clean(dir)
	if !path.IsAbs(dir) && dir != ".." && !strings.HasPrefix(dir, "../") {
		dir = path.Join("/workspace", dir)
	}
	if dir != "/workspace" && !strings.HasPrefix(dir, "/workspace/") {
		return ErrValidation("workdir must name a directory inside /workspace")
	}
	r.SandboxID, r.Workdir = id.String(), dir
	return validateSandboxJobSecrets(r.Secrets)
}

// CaptureSandboxJobWorkspaceResponse identifies the snapshot reserved for an attempt.
type CaptureSandboxJobWorkspaceResponse struct {
	SnapshotID string `json:"snapshot_id"`
}

// SubmitSandboxJobWorkspaceRerunRequest admits the captured source as a new job.
type SubmitSandboxJobWorkspaceRerunRequest struct {
	SandboxJobWorkspaceRerunRequest
	SnapshotID string `json:"snapshot_id"`
}

// SandboxWorkspaceCaptureTimeout includes time to return the captured
// workspace receipt after the control-plane request budget ends.
const SandboxWorkspaceCaptureTimeout = SandboxDataTimeout + 5*time.Second

var sandboxWorkspaceCaptureTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxWorkspaceCaptureTimeout)
})

// RerunSandboxJobFromWorkspace captures and admits a job using separate replay
// steps, so retrying admission can reuse an already captured workspace.
func (c *Client) RerunSandboxJobFromWorkspace(ctx context.Context, id, key string, req SandboxJobWorkspaceRerunRequest) (SandboxJob, error) {
	var job SandboxJob
	origin, err := uuid.Parse(id)
	if err != nil {
		return job, ErrValidation("job_id must be a sandbox job ID")
	}
	if !ValidSandboxJobKey(key) {
		return job, ErrValidation("Idempotency-Key must contain 1 to 128 printable ASCII characters without spaces")
	}
	if prob := req.Normalize(); prob != nil {
		return job, prob
	}
	jobPath := sandboxJobPath(origin.String())
	var source CaptureSandboxJobWorkspaceResponse
	captureHTTP := c.uploadHTTP()
	if !c.requestTimeoutExplicit {
		client := *c
		client.http = captureHTTP
		captureHTTP = client.sandboxSessionWithTimeout(c.token, SandboxWorkspaceCaptureTimeout, sandboxWorkspaceCaptureTransport).http
	}
	err = c.doWithClientAndIdempotencyKey(ctx, captureHTTP, http.MethodPost, jobPath+"/workspace-source", req, &source, key)
	if err != nil {
		return job, fmt.Errorf("capture the sandbox workspace: %w", err)
	}
	snapshot, err := uuid.Parse(source.SnapshotID)
	if err != nil {
		return job, fmt.Errorf("the sandbox workspace capture did not return a valid snapshot ID: %w", err)
	}
	submit := SubmitSandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceRerunRequest: req, SnapshotID: snapshot.String()}
	err = c.doWithIdempotencyKey(ctx, http.MethodPost, jobPath+"/rerun-workspace", submit, &job, key)
	return job, err
}
