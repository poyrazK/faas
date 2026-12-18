package issueslack

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261218081654: a delivery whose account lost issue-slack is canceled
// before any token is opened; a failed release check retries it.
func TestSlackWorkerReleasedGate(t *testing.T) {
	opened := 0
	openToken := func([]byte) (string, error) { opened++; return "xoxb-fake-token", nil }
	cases := []struct {
		name       string
		released   bool
		err        error
		wantStatus string
		wantError  string
		wantErr    bool
	}{
		{name: "not released", wantStatus: "canceled", wantError: "destination_unavailable"},
		{name: "check fails", err: errors.New("database unavailable"), wantStatus: "failed", wantError: "transport_error", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &fakeStore{claims: []state.IssueSlackClaim{{Status: "in_flight", AppID: "app", AccountID: "acct"}}, ready: true}
			var seen state.IssueSlackClaim
			w := Worker{Store: s, OpenToken: openToken, Released: func(_ context.Context, c state.IssueSlackClaim) (bool, error) {
				seen = c
				return tc.released, tc.err
			}}
			ok, err := w.Step(t.Context())
			if !ok || (err != nil) != tc.wantErr || s.result.Status != tc.wantStatus || s.result.Error != tc.wantError {
				t.Fatalf("ok=%v err=%v result=%+v", ok, err, s.result)
			}
			if seen.AppID != "app" || seen.AccountID != "acct" || opened != 0 || s.begins != 0 {
				t.Fatalf("seen=%+v opened=%d begins=%d", seen, opened, s.begins)
			}
		})
	}
}
