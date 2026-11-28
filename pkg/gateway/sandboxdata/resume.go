package sandboxdata

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

// The implicit resume (ADR-20261122132055 §1): a data-plane call to a
// paused persistent session resumes it and waits up to SandboxResumeWaitSec,
// then runs on the session's new VM, or answers 503 with Retry-After. A
// session token names the node and instance the session ran on when it was
// minted, so a call reads the session's placement only when the token does
// not reach a running VM: a token minted while the session was paused, or a
// node that no longer runs it. Uploads read it first, since a sent body
// cannot be sent again.

// Placement is where a session runs now; NodeID and InstanceID are empty
// while it has no VM.
type Placement struct {
	State      string
	NodeID     string
	InstanceID string
}

// Sessions reads a session's placement and asks for its resume. A refusal
// the customer should see (a plan without persistent sessions) is an
// *api.Problem.
type Sessions interface {
	SandboxPlacement(ctx context.Context, accountID, sandboxID string) (Placement, error)
	ResumeSandbox(ctx context.Context, accountID, sandboxID string) error
}

// ErrSessionNotFound is a session the account does not have.
var ErrSessionNotFound = errors.New("sandboxdata: no such sandbox session")

// resumePollInterval is how often a waiting call reads the placement.
const resumePollInterval = 500 * time.Millisecond

// resumeRetryAfterSec is the Retry-After of a call that outwaited a resume.
const resumeRetryAfterSec = 2

func (h *Handler) resumeWait() time.Duration {
	if h.ResumeWait > 0 {
		return h.ResumeWait
	}
	return time.Duration(api.SandboxResumeWaitSec) * time.Second
}

func sessionEndedProblem() *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Sandbox not found", "the session has ended")
}

func resumingProblem(state string) *api.Problem {
	return api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxNotReady, "Sandbox resuming",
		"the session is "+state+"; retry the call shortly").WithHeader("Retry-After", strconv.Itoa(resumeRetryAfterSec))
}

// relocate finds the VM a session runs on now, resuming a paused session
// first, and answers the claims with that placement.
func (h *Handler) relocate(ctx context.Context, c sandboxtoken.Claims) (sandboxtoken.Claims, *api.Problem) {
	p, err := h.Sessions.SandboxPlacement(ctx, c.AccountID, c.SandboxID)
	return h.relocateFrom(ctx, c, p, err)
}

// relocateFrom is relocate after its first read of the placement.
func (h *Handler) relocateFrom(ctx context.Context, c sandboxtoken.Claims, p Placement, err error) (sandboxtoken.Claims, *api.Problem) {
	// The wait is wall time, not h.now(), which verifies tokens.
	deadline := time.Now().Add(h.resumeWait())
	asked := false
	for read := false; ; read = true {
		if read {
			p, err = h.Sessions.SandboxPlacement(ctx, c.AccountID, c.SandboxID)
		}
		var problem *api.Problem
		switch {
		case errors.Is(err, ErrSessionNotFound):
			return c, sessionEndedProblem()
		case err != nil:
			return c, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Sandbox unavailable", "the session could not be found right now; retry")
		}
		switch p.State {
		case "ready", "frozen":
			if p.NodeID != "" && p.InstanceID != "" && (p.NodeID != c.NodeID || p.InstanceID != c.InstanceID) {
				moved := c
				moved.NodeID, moved.InstanceID = p.NodeID, p.InstanceID
				return moved, nil
			}
			// Still recorded on the VM the call missed: it was just lost, and
			// agentd records that within a lease.
		case "paused":
			if !asked {
				if err := h.Sessions.ResumeSandbox(ctx, c.AccountID, c.SandboxID); err != nil {
					if errors.As(err, &problem) {
						return c, problem
					}
					if errors.Is(err, ErrSessionNotFound) {
						return c, sessionEndedProblem()
					}
					return c, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Sandbox unavailable", "the session's resume could not be asked for; retry")
				}
				asked = true
				if h.Log != nil {
					h.Log.Info("sandboxdata: resuming a paused session for a call", "sandbox_id", c.SandboxID)
				}
			}
		case "queued", "starting", "pausing", "resuming":
			// A pause finishes before the resume is asked for.
		default:
			return c, sessionEndedProblem()
		}
		if !time.Now().Add(resumePollInterval).Before(deadline) {
			return c, resumingProblem(p.State)
		}
		timer := time.NewTimer(resumePollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return c, api.NewProblem(http.StatusGatewayTimeout, api.CodeInternal, "Sandbox call interrupted", "the call ended while the session resumed")
		case <-timer.C:
		}
	}
}

// placeForUpload checks an upload's claims against the session's placement
// before the body is sent.
func (h *Handler) placeForUpload(ctx context.Context, c sandboxtoken.Claims) (sandboxtoken.Claims, *api.Problem) {
	p, err := h.Sessions.SandboxPlacement(ctx, c.AccountID, c.SandboxID)
	if err == nil && (p.State == "ready" || p.State == "frozen") && p.NodeID == c.NodeID && p.InstanceID == c.InstanceID {
		return c, nil
	}
	return h.relocateFrom(ctx, c, p, err)
}
