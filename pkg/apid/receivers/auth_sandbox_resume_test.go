package receivers

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
)

type fakeSandboxResumer struct {
	st  SandboxCallState
	pl  SandboxResumePlacement
	err error
}

func (f fakeSandboxResumer) ResumeForCall(context.Context, string) (SandboxCallState, error) {
	return f.st, f.err
}

func (f fakeSandboxResumer) ResumeForPreview(context.Context, string) (SandboxResumePlacement, error) {
	return f.pl, f.err
}

func (f fakeSandboxResumer) ResumeForFileLink(context.Context, string) (SandboxResumePlacement, error) {
	return f.pl, f.err
}

// adr: 20261122132055 §1 — a gateway asks apid to resume a data-plane call's
// session: apid answers the session's state and, once it runs, a fresh token;
// an ended session is NotFound and a platform without persistent sessions
// FailedPrecondition, which the gateway turns into the call's own answer.
func TestAuthReceiverResumeSandboxForCall(t *testing.T) {
	exp := time.UnixMilli(1_800_000_000_000)
	for name, tc := range map[string]struct {
		resumer SandboxResumer
		token   string
		code    codes.Code
		want    *apidpb.ResumeSandboxForCallResponse
	}{
		"fresh token": {resumer: fakeSandboxResumer{st: SandboxCallState{State: "ready", Token: "t2", TokenExpiresAt: exp}}, token: "t1",
			want: &apidpb.ResumeSandboxForCallResponse{State: "ready", Token: "t2", TokenExpiresAtUnixMs: exp.UnixMilli()}},
		"resuming":    {resumer: fakeSandboxResumer{st: SandboxCallState{State: "resuming"}}, token: "t1", want: &apidpb.ResumeSandboxForCallResponse{State: "resuming"}},
		"gone":        {resumer: fakeSandboxResumer{err: ErrSandboxCallGone}, token: "t1", code: codes.NotFound},
		"off":         {resumer: fakeSandboxResumer{err: ErrSandboxResumeOff}, token: "t1", code: codes.FailedPrecondition},
		"downgraded":  {resumer: fakeSandboxResumer{err: ErrSandboxResumePlan}, token: "t1", code: codes.PermissionDenied},
		"store error": {resumer: fakeSandboxResumer{err: errors.New("db down")}, token: "t1", code: codes.Unavailable},
		"no token":    {resumer: fakeSandboxResumer{}, code: codes.InvalidArgument},
		"no sessions": {token: "t1", code: codes.Unavailable},
	} {
		t.Run(name, func(t *testing.T) {
			r := &authReceiver{}
			if tc.resumer != nil {
				WithSandboxResumer(tc.resumer)(r)
			}
			resp, err := r.ResumeSandboxForCall(t.Context(), &apidpb.ResumeSandboxForCallRequest{Token: tc.token})
			if status.Code(err) != tc.code {
				t.Fatalf("err = %v, want %v", err, tc.code)
			}
			if tc.want != nil && (resp.GetState() != tc.want.GetState() || resp.GetToken() != tc.want.GetToken() ||
				resp.GetTokenExpiresAtUnixMs() != tc.want.GetTokenExpiresAtUnixMs()) {
				t.Fatalf("resp = %+v, want %+v", resp, tc.want)
			}
		})
	}
}

// adr: 20261122132055 — a private preview request resumes its session and
// gets the session's placement, never a session token; refusals map as for
// a call.
func TestAuthReceiverResumeSandboxForPreview(t *testing.T) {
	r := &authReceiver{}
	WithSandboxResumer(fakeSandboxResumer{pl: SandboxResumePlacement{State: "ready", NodeID: "node-b", InstanceID: "vm-2"}})(r)
	resp, err := r.ResumeSandboxForPreview(t.Context(), &apidpb.ResumeSandboxForPreviewRequest{PreviewToken: "p1"})
	if err != nil || resp.GetState() != "ready" || resp.GetNodeId() != "node-b" || resp.GetInstanceId() != "vm-2" {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	if _, err := r.ResumeSandboxForPreview(t.Context(), &apidpb.ResumeSandboxForPreviewRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no token: %v", err)
	}
	WithSandboxResumer(fakeSandboxResumer{err: ErrSandboxResumePlan})(r)
	if _, err := r.ResumeSandboxForPreview(t.Context(), &apidpb.ResumeSandboxForPreviewRequest{PreviewToken: "p1"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("downgraded: %v", err)
	}
}

// adr: 20261027090013 amendment "file links" — a file link's request gets
// its session's placement, resuming a paused one.
func TestAuthReceiverResumeSandboxForFileLink(t *testing.T) {
	r := &authReceiver{}
	WithSandboxResumer(fakeSandboxResumer{pl: SandboxResumePlacement{State: "ready", NodeID: "node-b", InstanceID: "vm-2"}})(r)
	resp, err := r.ResumeSandboxForFileLink(t.Context(), &apidpb.ResumeSandboxForFileLinkRequest{FileToken: "f1"})
	if err != nil || resp.GetNodeId() != "node-b" || resp.GetInstanceId() != "vm-2" {
		t.Fatalf("resp = %+v, %v", resp, err)
	}
	if _, err := r.ResumeSandboxForFileLink(t.Context(), &apidpb.ResumeSandboxForFileLinkRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("no token: %v", err)
	}
	WithSandboxResumer(fakeSandboxResumer{err: ErrSandboxCallGone})(r)
	if _, err := r.ResumeSandboxForFileLink(t.Context(), &apidpb.ResumeSandboxForFileLinkRequest{FileToken: "f1"}); status.Code(err) != codes.NotFound {
		t.Fatalf("gone: %v", err)
	}
}
