package receivers

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
)

// SandboxResumer serves gateways' implicit resumes (ADR-20261122132055 §1):
// a data-plane call whose session token no longer reaches a VM. apid is the
// only writer of the resume request and the only signer of tokens.
type SandboxResumer interface {
	// ResumeForCall verifies token, asks a paused session to resume, and
	// answers the session's state with a fresh token once it runs.
	// ErrSandboxCallGone: the token is not apid's or the session ended or
	// is closing. ErrSandboxResumeOff: persistent sessions are off.
	// ErrSandboxResumePlan: the account's plan has none.
	ResumeForCall(ctx context.Context, token string) (SandboxCallState, error)
}

// SandboxCallState is where a session stands for a call: its state and, once
// it runs on a VM, a fresh token naming that VM.
type SandboxCallState struct {
	State          string
	Token          string
	TokenExpiresAt time.Time
}

var (
	// ErrSandboxCallGone answers NotFound.
	ErrSandboxCallGone = errors.New("receivers: no live sandbox session for the token")
	// ErrSandboxResumeOff answers FailedPrecondition.
	ErrSandboxResumeOff = errors.New("receivers: persistent sandbox sessions are off")
	// ErrSandboxResumePlan answers PermissionDenied: the account's plan has
	// no persistent sessions, and the session stays paused.
	ErrSandboxResumePlan = errors.New("receivers: the account's plan has no persistent sandbox sessions")
)

// WithSandboxResumer lets the Auth service answer gateways' implicit
// resumes.
func WithSandboxResumer(resumer SandboxResumer) AuthOption {
	return func(r *authReceiver) { r.sandboxResumer = resumer }
}

// ResumeSandboxForCall serves a data-plane call whose token no longer
// reaches a VM.
func (r *authReceiver) ResumeSandboxForCall(ctx context.Context, req *apidpb.ResumeSandboxForCallRequest) (*apidpb.ResumeSandboxForCallResponse, error) {
	if r.sandboxResumer == nil {
		return nil, status.Error(codes.Unavailable, "sandbox sessions are not configured")
	}
	if req.GetToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "token is required")
	}
	st, err := r.sandboxResumer.ResumeForCall(ctx, req.GetToken())
	switch {
	case errors.Is(err, ErrSandboxCallGone):
		return nil, status.Error(codes.NotFound, "no live sandbox session for the token")
	case errors.Is(err, ErrSandboxResumeOff):
		return nil, status.Error(codes.FailedPrecondition, "persistent sandbox sessions are off")
	case errors.Is(err, ErrSandboxResumePlan):
		return nil, status.Error(codes.PermissionDenied, "the account's plan has no persistent sandbox sessions")
	case err != nil:
		return nil, status.Error(codes.Unavailable, "could not resume the sandbox session")
	}
	resp := &apidpb.ResumeSandboxForCallResponse{State: st.State, Token: st.Token}
	if st.Token != "" {
		resp.TokenExpiresAtUnixMs = st.TokenExpiresAt.UnixMilli()
	}
	return resp, nil
}
