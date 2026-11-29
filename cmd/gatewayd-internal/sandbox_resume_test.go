package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

type fakeResumeClient struct {
	state, fresh string
	err          error
}

func (f fakeResumeClient) ResumeSandboxForCall(context.Context, string) (string, string, error) {
	return f.state, f.fresh, f.err
}

// adr: 20261122132055 §1 — apid's codes for an implicit resume map to the
// data-plane handler's errors: NotFound ends the call as 404, and an apid
// that cannot resume (persistent sessions off, or a release before implicit
// resume) leaves the call its own answer.
func TestSandboxResumerMapsApidCodes(t *testing.T) {
	wrapped := func(c codes.Code) error {
		return fmt.Errorf("apidgrpc: ResumeSandboxForCall: %w", status.Error(c, "x"))
	}
	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"gone":             {err: wrapped(codes.NotFound), want: sandboxdata.ErrResumeGone},
		"off":              {err: wrapped(codes.FailedPrecondition), want: sandboxdata.ErrResumeUnavailable},
		"older apid":       {err: wrapped(codes.Unimplemented), want: sandboxdata.ErrResumeUnavailable},
		"downgraded":       {err: wrapped(codes.PermissionDenied), want: sandboxdata.ErrResumePlan},
		"apid unreachable": {err: wrapped(codes.Unavailable)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := sandboxResumer{client: fakeResumeClient{err: tc.err}}.ResumeForCall(t.Context(), "t")
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (err == nil || errors.Is(err, sandboxdata.ErrResumeGone) || errors.Is(err, sandboxdata.ErrResumeUnavailable)) {
				t.Fatalf("err = %v, want apid's own error", err)
			}
		})
	}
	got, err := sandboxResumer{client: fakeResumeClient{state: "ready", fresh: "t2"}}.ResumeForCall(t.Context(), "t")
	if err != nil || got.State != "ready" || got.Token != "t2" {
		t.Fatalf("ResumeForCall = %+v, %v", got, err)
	}
}
