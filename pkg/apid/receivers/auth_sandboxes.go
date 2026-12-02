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
	// ResumeForPreview is ResumeForCall for a private preview request: it
	// verifies a preview token and answers the session's placement, never a
	// session token.
	ResumeForPreview(ctx context.Context, previewToken string) (SandboxResumePlacement, error)
	// ResumeForFileLink is ResumeForPreview for a file link's token.
	ResumeForFileLink(ctx context.Context, fileToken string) (SandboxResumePlacement, error)
}

// SandboxResumePlacement is where a session stands for a preview request or
// a file link:
// its state and, once it runs, its node and instance.
type SandboxResumePlacement struct {
	State      string
	NodeID     string
	InstanceID string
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
	if err != nil {
		return nil, sandboxResumeStatus(err)
	}
	resp := &apidpb.ResumeSandboxForCallResponse{State: st.State, Token: st.Token}
	if st.Token != "" {
		resp.TokenExpiresAtUnixMs = st.TokenExpiresAt.UnixMilli()
	}
	return resp, nil
}

// ResumeSandboxForPreview serves a private preview request to a paused
// session; it answers a placement, never a session token.
func (r *authReceiver) ResumeSandboxForPreview(ctx context.Context, req *apidpb.ResumeSandboxForPreviewRequest) (*apidpb.SandboxResumePlacement, error) {
	if r.sandboxResumer == nil {
		return nil, status.Error(codes.Unavailable, "sandbox sessions are not configured")
	}
	if req.GetPreviewToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "preview_token is required")
	}
	p, err := r.sandboxResumer.ResumeForPreview(ctx, req.GetPreviewToken())
	if err != nil {
		return nil, sandboxResumeStatus(err)
	}
	return placementResponse(p), nil
}

// ResumeSandboxForFileLink serves a request on a sandbox file link.
func (r *authReceiver) ResumeSandboxForFileLink(ctx context.Context, req *apidpb.ResumeSandboxForFileLinkRequest) (*apidpb.SandboxResumePlacement, error) {
	if r.sandboxResumer == nil {
		return nil, status.Error(codes.Unavailable, "sandbox sessions are not configured")
	}
	if req.GetFileToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "file_token is required")
	}
	p, err := r.sandboxResumer.ResumeForFileLink(ctx, req.GetFileToken())
	if err != nil {
		return nil, sandboxResumeStatus(err)
	}
	return placementResponse(p), nil
}

func placementResponse(p SandboxResumePlacement) *apidpb.SandboxResumePlacement {
	return &apidpb.SandboxResumePlacement{State: p.State, NodeId: p.NodeID, InstanceId: p.InstanceID}
}

// sandboxResumeStatus is a resume refusal's gRPC status.
func sandboxResumeStatus(err error) error {
	switch {
	case errors.Is(err, ErrSandboxCallGone):
		return status.Error(codes.NotFound, "no live sandbox session for the token")
	case errors.Is(err, ErrSandboxResumeOff):
		return status.Error(codes.FailedPrecondition, "persistent sandbox sessions are off")
	case errors.Is(err, ErrSandboxResumePlan):
		return status.Error(codes.PermissionDenied, "the account's plan has no persistent sandbox sessions")
	}
	return status.Error(codes.Unavailable, "could not resume the sandbox session")
}
