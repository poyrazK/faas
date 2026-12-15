package api

import (
	"context"
	"errors"
	"net/http"
	"path"
	"strings"
	"time"
)

// SandboxJobDebugSession describes a fresh sandbox for debugging a retained job.
// Ready means its pinned source is in place and Workdir can be used for commands.
type SandboxJobDebugSession struct {
	JobID             string                  `json:"job_id"`
	SandboxID         string                  `json:"sandbox_id"`
	State             string                  `json:"state"`
	ExpiresAt         time.Time               `json:"expires_at"`
	SnapshotID        string                  `json:"snapshot_id,omitempty"`
	Checkout          *SandboxCheckoutRequest `json:"checkout,omitempty"`
	Template          string                  `json:"template,omitempty"`
	TemplateBuildID   string                  `json:"template_build_id,omitempty"`
	MaxCommandSeconds int                     `json:"max_command_seconds"`
	Workdir           string                  `json:"workdir,omitempty"`
	Ready             bool                    `json:"ready"`
	Problem           *Problem                `json:"problem,omitempty"`
}

func (c *Client) CreateSandboxJobDebugSession(ctx context.Context, jobID, key string) (SandboxJobDebugSession, error) {
	var out SandboxJobDebugSession
	err := c.doWithClientAndIdempotencyKey(ctx, c.sandboxJobAdmissionHTTP(true), http.MethodPost, sandboxJobPath(jobID)+"/debug", nil, &out, key)
	if err == nil && (!strings.EqualFold(out.JobID, jobID) || out.SandboxID == "" || (out.Checkout == nil) == (out.SnapshotID == "")) {
		err = errors.New("invalid sandbox debug session receipt")
	}
	return out, err
}

// PrepareSandboxJobDebugSession waits for provisioning and imports a pinned
// repository through the existing idempotent checkout route. A pending
// result can be prepared again without admitting a new session.
func (c *Client) PrepareSandboxJobDebugSession(ctx context.Context, debug SandboxJobDebugSession, wait time.Duration) (SandboxJobDebugSession, error) {
	if wait <= 0 {
		return debug, nil
	}
	boot, stop := context.WithTimeout(ctx, wait)
	defer stop()
	for {
		sb, err := c.GetSandbox(boot, debug.SandboxID)
		if err != nil {
			if ctx.Err() == nil && errors.Is(boot.Err(), context.DeadlineExceeded) {
				return debug, nil
			}
			return debug, err
		}
		debug.State, debug.ExpiresAt = sb.State, sb.ExpiresAt
		switch {
		case sb.CloseRequestedAt != nil:
			return debug, debugSessionEnded(debug, sb)
		case sb.State == "ready" || sb.State == "frozen":
			stop()
			return c.prepareDebugWorkspace(ctx, debug, sb)
		case sb.State == "closed" || sb.State == "expired" || sb.State == "failed":
			return debug, debugSessionEnded(debug, sb)
		}
		select {
		case <-boot.Done():
			return debug, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) prepareDebugWorkspace(ctx context.Context, debug SandboxJobDebugSession, sb Sandbox) (SandboxJobDebugSession, error) {
	if sb.ID != debug.SandboxID || sb.SnapshotID != debug.SnapshotID {
		return debug, errors.New("the ready sandbox did not match the debug session receipt")
	}
	if debug.Checkout == nil {
		debug.Workdir, debug.Ready = "/workspace", true
		return debug, nil
	}
	narrow, stop := context.WithTimeout(ctx, SandboxCheckoutTimeout+5*time.Second)
	defer stop()
	receipt, err := c.checkoutSandboxWithKey(narrow, debug.SandboxID, *debug.Checkout, "job-debug-checkout-"+debug.SandboxID)
	if err != nil {
		return debug, err
	}
	if receipt.SandboxID != debug.SandboxID || receipt.CommitSHA != debug.Checkout.Ref ||
		!strings.EqualFold(receipt.Repository, debug.Checkout.Repository) ||
		!strings.HasPrefix(receipt.Workdir, "/workspace/") || path.Clean(receipt.Workdir) != receipt.Workdir ||
		strings.ContainsRune(receipt.Workdir, 0) {
		return debug, errors.New("the checkout did not match the pinned debug source")
	}
	debug.Workdir, debug.Ready = receipt.Workdir, true
	return debug, nil
}

// SandboxDebugPreparationProblem preserves the session receipt if provisioning
// or checkout fails after admission.
func SandboxDebugPreparationProblem(err error) *Problem {
	if err == nil {
		return nil
	}
	var remote *APIError
	if errors.As(err, &remote) {
		return &remote.Problem
	}
	return ErrCapacity("could not prepare the debug sandbox workspace")
}

func debugSessionEnded(debug SandboxJobDebugSession, sb Sandbox) error {
	problem := NewProblem(http.StatusConflict, CodeSandboxEnded, "Debug sandbox ended", "the debug sandbox closed or expired before source preparation finished")
	if sb.Outcome != nil {
		problem = NewProblem(http.StatusConflict, sb.Outcome.Code, "Debug sandbox ended", sb.Outcome.Message)
		if sb.Outcome.Code == CodeSandboxTemplateBuildUnavailable {
			problem = ErrSandboxTemplateBuildUnavailable(debug.Template, debug.TemplateBuildID)
		}
	}
	return &APIError{Problem: *problem}
}
