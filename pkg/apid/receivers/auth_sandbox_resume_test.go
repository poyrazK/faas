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
	err error
}

func (f fakeSandboxResumer) ResumeForCall(context.Context, string) (SandboxCallState, error) {
	return f.st, f.err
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
