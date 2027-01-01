// Tests for grpcerr. Round-trip every Code*, the limit/observed/docs
// metadata, and the edge cases (nil, unknown code, foreign error).

package grpcerr_test

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestToStatus_NilIsNil(t *testing.T) {
	if err := grpcerr.ToStatus(nil); err != nil {
		t.Fatalf("nil Problem must produce nil error, got %v", err)
	}
}

func TestFromStatus_NilIsNil(t *testing.T) {
	if p, ok := grpcerr.FromStatus(nil); !ok || p != nil {
		t.Fatalf("nil error must produce (nil, true), got (%v, %v)", p, ok)
	}
}

func TestRoundTrip_StableCodes(t *testing.T) {
	cases := []struct {
		code  string
		grpc  codes.Code
		title string
	}{
		{api.CodePlanLimitRAM, codes.ResourceExhausted, "Plan RAM cap"},
		{api.CodePlanLimitApps, codes.ResourceExhausted, "Plan apps cap"},
		{api.CodeValidation, codes.InvalidArgument, "Validation"},
		{api.CodeInvalidRef, codes.InvalidArgument, "Invalid ref"},
		{api.CodeNotFound, codes.NotFound, "Not found"},
		{api.CodeGitHubInstallNotFound, codes.NotFound, "GitHub install not found"},
		{api.CodeGitHubAccountConflict, codes.AlreadyExists, "GitHub deployment connection could not be saved"},
		{api.CodeSourceRefUnavailable, codes.Unavailable, "Source ref unavailable"},
		{api.CodeUnauthorized, codes.PermissionDenied, "Unauthorized"},
		{api.CodeCapacity, codes.ResourceExhausted, "No capacity"},
		{api.CodeSnapshotBackoff, codes.ResourceExhausted, "Snapshot backoff"},
		{api.CodeNotImplemented, codes.Unimplemented, "Not implemented"},
		{api.CodeDatabaseCutoverFenced, codes.FailedPrecondition, "Database cutover in progress"},
		{api.CodeSandboxCredentialBrokerUnsupported, codes.FailedPrecondition, "Credential broker unavailable"},
		{api.CodeAppAdmissionUnavailable, codes.Unavailable, "App admission unavailable"},
		{api.CodeInstanceNotFreezable, codes.FailedPrecondition, "Instance not freezable"},
		{api.CodeInstanceBusy, codes.FailedPrecondition, "Instance busy"},
		{api.CodeFrozenInstanceRefused, codes.FailedPrecondition, "Instance frozen"},
		{api.CodeInstanceFrozen, codes.Unavailable, "Instance frozen"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			p := api.NewProblem(int(tc.grpc), tc.code, tc.title, "we hit the cap").
				WithLimit(42, 50).
				WithDocs("https://docs.gregale.dev/plans")
			err := grpcerr.ToStatus(p)
			if err == nil {
				t.Fatalf("ToStatus produced nil")
			}
			if !grpcerr.IsCode(err, tc.grpc) {
				t.Fatalf("code = %v, want %v", status.Code(err), tc.grpc)
			}

			got, ok := grpcerr.FromStatus(err)
			if !ok {
				t.Fatalf("FromStatus did not recognise our own error: %v", err)
			}
			if got.Code != tc.code {
				t.Errorf("code round-trip: %q → %q", tc.code, got.Code)
			}
			if got.Detail == "" || !strings.Contains(got.Detail, "we hit the cap") {
				t.Errorf("detail round-trip: %q", got.Detail)
			}
			if got.DocsURL != "https://docs.gregale.dev/plans" {
				t.Errorf("docs_url round-trip: %q", got.DocsURL)
			}
			if got.Limit == nil || *got.Limit != 42 {
				t.Errorf("limit round-trip: %v", got.Limit)
			}
			if got.Observed == nil || *got.Observed != 50 {
				t.Errorf("observed round-trip: %v", got.Observed)
			}
		})
	}
}

func TestRoundTrip_CodeWaitForWarm(t *testing.T) {
	// PR-D (issue #462): CodeWaitForWarm is a 503 wire code, NOT
	// a 429. It shares the gRPC ResourceExhausted class with
	// CodePlanLimitConcur (the gRPC code is the lossy carrier),
	// but the FromStatus inverse lift re-derives the HTTP status
	// from StatusForCode. Pin both directions so the wire shape
	// stays intact across the codegen + reverse-lift boundary.
	p := api.NewProblem(
		api.StatusForCode(api.CodeWaitForWarm),
		api.CodeWaitForWarm,
		"Scale-out cooldown in effect",
		"App is on a scale-out cooldown; 5 more second(s) before the next wake is allowed.",
	).WithLimit(5, 3).
		WithDocs("https://docs.gregale.dev/scaling-policy#cooldown")

	err := grpcerr.ToStatus(p)
	if err == nil {
		t.Fatalf("ToStatus produced nil")
	}
	if !grpcerr.IsCode(err, codes.ResourceExhausted) {
		t.Fatalf("code = %v, want %v", status.Code(err), codes.ResourceExhausted)
	}

	got, ok := grpcerr.FromStatus(err)
	if !ok {
		t.Fatalf("FromStatus did not recognise our own error: %v", err)
	}
	if got.Code != api.CodeWaitForWarm {
		t.Errorf("code round-trip: got %q, want %q", got.Code, api.CodeWaitForWarm)
	}
	if got.Status != 503 {
		t.Errorf("status round-trip: got %d, want 503 (StatusForCode inverse lift)", got.Status)
	}
	if got.DocsURL != "https://docs.gregale.dev/scaling-policy#cooldown" {
		t.Errorf("docs_url round-trip: got %q", got.DocsURL)
	}
	if got.Limit == nil || *got.Limit != 5 {
		t.Errorf("limit round-trip: got %v, want 5", got.Limit)
	}
	if got.Observed == nil || *got.Observed != 3 {
		t.Errorf("observed round-trip: got %v, want 3", got.Observed)
	}
}

func TestRoundTrip_UnknownCodeFallsThroughToInternal(t *testing.T) {
	p := api.NewProblem(500, "definitely_new_code", "T", "D")
	err := grpcerr.ToStatus(p)
	if !grpcerr.IsCode(err, codes.Internal) {
		t.Fatalf("unknown code should map to Internal; got %v", status.Code(err))
	}
}

func TestFromStatus_ForeignError(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"plain", errors.New("plain error")},
		{"not_status", errors.New("not a status either")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, ours := grpcerr.FromStatus(tc.err)
			if ours {
				t.Fatalf("foreign error must not be marked as ours")
			}
			if p != nil {
				t.Fatalf("foreign error should yield (nil, false); got (%v, false)", p)
			}
		})
	}

	// Status from a foreign gRPC error: Method with no ErrorInfo in details.
	st := status.New(codes.Unauthenticated, "third-party token expired")
	got, ours := grpcerr.FromStatus(st.Err())
	if ours {
		t.Fatalf("foreign status must not be marked as ours")
	}
	if got == nil || got.Code != "internal" {
		t.Fatalf("foreign status should yield a synthetic Problem with Code=internal; got %+v", got)
	}
	if got.Title == "" {
		t.Fatalf("foreign status should carry the status message as Title")
	}
}

func TestDetailsAttach(t *testing.T) {
	p := api.NewProblem(int(codes.ResourceExhausted), api.CodePlanLimitRAM,
		"RAM cap", "Hobby plan caps at 256 MiB; requested 512.").
		WithLimit(256, 512).
		WithDocs("https://docs.gregale.dev/plans#ram")
	err := grpcerr.ToStatus(p)

	st, ok := status.FromError(err)
	if !ok {
		t.Fatal("not a status")
	}

	// Find an ErrorInfo among the details.
	var ei *errdetails.ErrorInfo
	for _, det := range st.Details() {
		if x, ok := det.(*errdetails.ErrorInfo); ok {
			ei = x
		}
	}
	if ei == nil {
		t.Fatalf("expected *ErrorInfo in details, got %T", st.Details()[0])
	}
	if ei.Reason != api.CodePlanLimitRAM {
		t.Errorf("reason = %q, want %q", ei.Reason, api.CodePlanLimitRAM)
	}
	if ei.Metadata["docs_url"] != "https://docs.gregale.dev/plans#ram" {
		t.Errorf("docs_url = %q", ei.Metadata["docs_url"])
	}
	if ei.Metadata["limit"] != "256" {
		t.Errorf("limit metadata = %q", ei.Metadata["limit"])
	}
	if ei.Metadata["observed"] != "512" {
		t.Errorf("observed metadata = %q", ei.Metadata["observed"])
	}
}

func TestFromStatus_RecoversHTTPStatusFromCode(t *testing.T) {
	// The gRPC code is lossy (both map to ResourceExhausted); FromStatus must
	// recover the distinct HTTP status from the stable Code so the gateway's
	// wake-denial path emits 503 vs 429 correctly instead of WriteHeader(0).
	proLimits, _ := api.LimitsFor(api.PlanPro)
	freeLimits, _ := api.LimitsFor(api.PlanFree)
	cases := []struct {
		prob       *api.Problem
		wantStatus int
	}{
		{api.ErrCapacity("no headroom"), 503},
		{api.ErrGitHubAccountConflict(), http.StatusConflict},
		{api.ErrSnapshotBackoff(5), 503},
		{api.ErrPlanLimitConcurrency(proLimits, 5), 429},
		{api.ErrPlanLimitRAM(freeLimits, 512), 403},
	}
	for _, tc := range cases {
		t.Run(tc.prob.Code, func(t *testing.T) {
			got, ok := grpcerr.FromStatus(grpcerr.ToStatus(tc.prob))
			if !ok {
				t.Fatalf("FromStatus did not recognise our error")
			}
			if got.Status != tc.wantStatus {
				t.Errorf("status = %d, want %d", got.Status, tc.wantStatus)
			}
		})
	}
}

func TestNew_Convenience(t *testing.T) {
	err := grpcerr.New(codes.ResourceExhausted, api.CodeCapacity,
		"No slot", "Box at MaxSlots")
	if !grpcerr.IsCode(err, codes.ResourceExhausted) {
		t.Fatalf("code mismatch: %v", status.Code(err))
	}
	p, ok := grpcerr.FromStatus(err)
	if !ok || p.Code != api.CodeCapacity {
		t.Fatalf("FromStatus failed: %v %v", p, ok)
	}
}

// production-us hunt #4 (H4-23): a scan_critical Problem crossed vmmd ->
// schedd -> gatewayd and reached the customer titled "Fixable CRITICAL ...:
// Fixable CRITICAL ...", because each FromStatus lifted "Title: Detail" into
// both fields and the next ToStatus joined them again. Any number of hops
// must preserve Title and Detail exactly.
func TestProblemSurvivesRepeatedHops(t *testing.T) {
	want := &api.Problem{Code: api.CodeScanCritical, Title: "Fixable CRITICAL vulnerability in base ext4",
		Detail: `base "base/runner.ext4" has 5 fix-available CRITICAL Grype findings; refusing to boot`}
	err := grpcerr.ToStatus(want)
	for hop := 1; hop <= 3; hop++ {
		got, ok := grpcerr.FromStatus(err)
		if !ok || got.Title != want.Title || got.Detail != want.Detail || got.Code != want.Code {
			t.Fatalf("hop %d: got (%q, %q, %q), want (%q, %q, %q)", hop, got.Code, got.Title, got.Detail, want.Code, want.Title, want.Detail)
		}
		err = grpcerr.ToStatus(got)
	}
	if msg := status.Convert(err).Message(); strings.Count(msg, want.Title) != 1 {
		t.Fatalf("status message %q repeats the title", msg)
	}
}
