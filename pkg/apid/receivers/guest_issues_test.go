package receivers

// adr: 20261223211542 — captured issue events are decoded strictly and the
// sink's verdict becomes the outcome guest-init acts on.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
)

type fakeGuestIssueSink struct {
	from  GuestIssueIdentity
	event api.IssueEvent
	calls int
	err   error
}

func (f *fakeGuestIssueSink) RecordGuestIssue(_ context.Context, from GuestIssueIdentity, event api.IssueEvent) error {
	f.calls++
	f.from, f.event = from, event
	return f.err
}

func TestIngestGuestIssue(t *testing.T) {
	account, app, deployment := uuid.NewString(), uuid.NewString(), uuid.NewString()
	good := `{"exception_type":"TypeError","message":"boom"}`
	for name, tc := range map[string]struct {
		payload string
		codec   byte
		app     string
		err     error
		want    string
		calls   int
	}{
		"accepted":        {payload: good, want: guestSpansAccepted, calls: 1},
		"disabled":        {payload: good, err: ErrGuestIssueDisabled, want: guestSpansDisabled, calls: 1},
		"refused":         {payload: good, err: fmt.Errorf("%w: quota", ErrGuestIssueInvalid), want: guestSpansInvalid, calls: 1},
		"limited":         {payload: good, err: ErrGuestIssueLimited, want: guestSpansRateLimited, calls: 1},
		"store failure":   {payload: good, err: errors.New("db down"), want: guestSpansUnavailable, calls: 1},
		"not JSON":        {payload: "nope", want: guestSpansInvalid},
		"unknown field":   {payload: `{"account_id":"x"}`, want: guestSpansInvalid},
		"two objects":     {payload: good + good, want: guestSpansInvalid},
		"too large":       {payload: `{"message":"` + strings.Repeat("x", api.IssueEventMaxBytes) + `"}`, want: guestSpansInvalid},
		"other codec":     {payload: good, codec: api.TraceCodecGzipJSON, want: guestSpansInvalid},
		"no app identity": {payload: good, app: "app", want: guestSpansInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			sink := &fakeGuestIssueSink{err: tc.err}
			g := NewGuestSpansIngester(&fakeGuestSpansAccounts{}, peraccount.NewLimiter(), discardLogger()).WithIssues(sink)
			req := &apidpb.IngestGuestSpansRequest{AccountId: account, AppId: app, DeploymentId: deployment, InstanceId: "vm",
				Codec: uint32(api.TraceCodecJSON), Payload: []byte(tc.payload)}
			if tc.codec != 0 {
				req.Codec = uint32(tc.codec)
			}
			if tc.app != "" {
				req.AppId = tc.app
			}
			if got := g.ingestIssue(t.Context(), req); got != tc.want || sink.calls != tc.calls {
				t.Fatalf("outcome = %q after %d calls, want %q after %d", got, sink.calls, tc.want, tc.calls)
			}
			if tc.want == guestSpansAccepted && (sink.from != GuestIssueIdentity{account, app, deployment} || sink.event.Message != "boom") {
				t.Fatalf("recorded %+v %+v", sink.from, sink.event)
			}
		})
	}
	if got := NewGuestSpansIngester(&fakeGuestSpansAccounts{}, peraccount.NewLimiter(), discardLogger()).ingestIssue(t.Context(), &apidpb.IngestGuestSpansRequest{}); got != guestSpansUnavailable {
		t.Fatalf("without a sink: %q", got)
	}
}
