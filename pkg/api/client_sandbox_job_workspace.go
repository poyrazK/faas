package api

import (
	"context"
	"errors"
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
	SnapshotID string `json:"snapshot_id,omitempty"`
	Pending    bool   `json:"pending,omitempty"`
}

// SubmitSandboxJobWorkspaceRerunRequest admits the captured source as a new job.
type SubmitSandboxJobWorkspaceRerunRequest struct {
	SandboxJobWorkspaceRerunRequest
	SnapshotID string `json:"snapshot_id"`
}

// SandboxWorkspaceCaptureTimeout is the budget for one capture request,
// including time to return its receipt.
const SandboxWorkspaceCaptureTimeout = SandboxDataTimeout + 5*time.Second

var sandboxWorkspaceCaptureTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxWorkspaceCaptureTimeout)
})

// SandboxWorkspaceCapturePreference requests a pending receipt instead of
// waiting for a workspace archive inside one HTTP request.
const SandboxWorkspaceCapturePreference = "respond-async"
const SandboxWorkspaceCapturePollParam = "poll"

// SandboxWorkspaceCaptureOutcomeHeader identifies a recorded capture failure
// so clients can distinguish it from a temporary interruption while polling.
const SandboxWorkspaceCaptureOutcomeHeader = "X-Faas-Sandbox-Workspace-Capture-Outcome"
const SandboxWorkspaceCaptureOutcomeFailed = "failed"

type sandboxWorkspaceCaptureRequestError struct{ error }

func (e *sandboxWorkspaceCaptureRequestError) Error() string {
	return "capture the sandbox workspace: " + e.error.Error()
}

func (e *sandboxWorkspaceCaptureRequestError) Unwrap() error { return e.error }

// RerunSandboxJobFromWorkspace waits for a durable workspace capture, then
// admits the rerun with the same key. Canceling the wait leaves the capture
// available for a subsequent request.
func (c *Client) RerunSandboxJobFromWorkspace(ctx context.Context, id, key string, req SandboxJobWorkspaceRerunRequest) (SandboxJob, error) {
	ctx, cancel := context.WithTimeout(ctx, SandboxWorkspacePersistTimeout()+SandboxJobSnapshotAdmissionTimeout+2*time.Minute)
	defer cancel()
	poll, transientFailures := false, 0
	for {
		job, pending, err := c.rerunSandboxJobFromWorkspace(ctx, id, key, req, poll)
		delay := time.Second
		if err == nil {
			if !pending {
				return job, nil
			}
			poll, transientFailures = true, 0
		} else {
			var capture *sandboxWorkspaceCaptureRequestError
			if !errors.As(err, &capture) {
				return job, err
			}
			var problem *APIError
			if errors.As(err, &problem) && len(problem.Problem.HasHeader(SandboxWorkspaceCaptureOutcomeHeader)) > 0 {
				return job, err
			}
			now := time.Now()
			delay = max(delay, RetryAfterAt(err, now).Sub(now))
			switch {
			case problem != nil && problem.Problem.Code == CodeSandboxWorkspaceCaptureBusy:
				transientFailures = 0
			case poll && transientFailures < 2 && delay <= maxReadRetryDelay && TransientReadError(err):
				transientFailures++
			default:
				return job, err
			}
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return SandboxJob{}, fmt.Errorf("wait for the sandbox workspace capture: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// TryRerunSandboxJobFromWorkspace starts or checks a capture in one request.
// Pending tells the caller to make the same request again with the same key.
func (c *Client) TryRerunSandboxJobFromWorkspace(ctx context.Context, id, key string, req SandboxJobWorkspaceRerunRequest) (job SandboxJob, pending bool, err error) {
	return c.rerunSandboxJobFromWorkspace(ctx, id, key, req, true)
}

// RetrySandboxJobFromWorkspace retries a failed capture with the same key
// and returns pending if the capture has started but is still running.
func (c *Client) RetrySandboxJobFromWorkspace(ctx context.Context, id, key string, req SandboxJobWorkspaceRerunRequest) (job SandboxJob, pending bool, err error) {
	return c.rerunSandboxJobFromWorkspace(ctx, id, key, req, false)
}

func (c *Client) rerunSandboxJobFromWorkspace(ctx context.Context, id, key string, req SandboxJobWorkspaceRerunRequest, poll bool) (SandboxJob, bool, error) {
	var job SandboxJob
	origin, err := uuid.Parse(id)
	if err != nil {
		return job, false, ErrValidation("job_id must be a sandbox job ID")
	}
	if !ValidSandboxJobKey(key) {
		return job, false, ErrValidation("Idempotency-Key must contain 1 to 128 printable ASCII characters without spaces")
	}
	if prob := req.Normalize(); prob != nil {
		return job, false, prob
	}
	jobPath := sandboxJobPath(origin.String())
	var source CaptureSandboxJobWorkspaceResponse
	captureHTTP := c.uploadHTTP()
	if !c.requestTimeoutExplicit {
		client := *c
		client.http = captureHTTP
		captureHTTP = client.sandboxSessionWithTimeout(c.token, SandboxWorkspaceCaptureTimeout, sandboxWorkspaceCaptureTransport).http
	}
	capturePath := jobPath + "/workspace-source"
	if poll {
		capturePath += "?" + SandboxWorkspaceCapturePollParam + "=1"
	}
	headers := http.Header{"Prefer": {SandboxWorkspaceCapturePreference}}
	err = c.doWithClientAndHeadersAndIdempotencyKey(ctx, captureHTTP, http.MethodPost, capturePath, req, &source, key, headers)
	if err != nil {
		return job, false, &sandboxWorkspaceCaptureRequestError{err}
	}
	if source.Pending {
		return job, true, nil
	}
	snapshot, err := uuid.Parse(source.SnapshotID)
	if err != nil {
		return job, false, fmt.Errorf("the sandbox workspace capture did not return a valid snapshot ID: %w", err)
	}
	submit := SubmitSandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceRerunRequest: req, SnapshotID: snapshot.String()}
	err = c.doWithClientAndIdempotencyKey(ctx, c.sandboxJobAdmissionHTTP(true), http.MethodPost, jobPath+"/rerun-workspace", submit, &job, key)
	return job, false, err
}
