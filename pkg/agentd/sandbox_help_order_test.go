package agentd

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// helpOrderStore notes the order a help request's writes arrive in.
type helpOrderStore struct {
	artifactDispatchStore
	calls []string
}

func (s *helpOrderStore) FinishSandboxAction(context.Context, string, string, *int, []byte, agentstore.SandboxActionKept) error {
	s.calls = append(s.calls, "finish")
	return nil
}

func (s *helpOrderStore) RecordSandboxDesktopHelp(context.Context, string, string, string, string, time.Duration) (bool, error) {
	s.calls = append(s.calls, "desktop help")
	return true, nil
}

func (s *helpOrderStore) RecordSandboxBrowserHelp(context.Context, string, string, string, string, time.Duration) (bool, error) {
	s.calls = append(s.calls, "browser help")
	return true, nil
}

// adr: 20261215080439 amendment 6 — a help request is recorded before its
// action finishes: a hosted run parks once it has, and a request recorded
// after that falls under the notification interval. A failed one records
// nothing.
func TestHelpIsRecordedBeforeItsActionFinishes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		browser bool
		code    int
		want    []string
	}{
		{name: "desktop", want: []string{"desktop help", "finish"}},
		{name: "browser", browser: true, want: []string{"browser help", "finish"}},
		{name: "failed", code: 1, want: []string{"finish"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &helpOrderStore{}
			s := &Sandboxes{store: st, now: time.Now}
			as := &actionSession{ss: &session{claim: agentstore.SandboxClaim{Browser: tc.browser}}, running: "help",
				helpReason: api.SandboxDesktopHelpReasons[0]}
			s.endAction(context.Background(), as, "help", &tc.code, nil, agentstore.SandboxActionKept{})
			if !slices.Equal(st.calls, tc.want) {
				t.Fatalf("calls = %v, want %v", st.calls, tc.want)
			}
		})
	}
}
