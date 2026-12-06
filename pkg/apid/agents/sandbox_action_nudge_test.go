// adr: 20261124075005 amendment 20 — an ended action's result is delivered
// as agentd's end notification arrives, not on the next poll.
package agents_test

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/agents"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// nudgingSessions counts delivery passes and sends the end notifications
// the test pushes into nudges.
type nudgingSessions struct {
	*fakeBrowserSessions
	nudges chan string
	passes atomic.Int32
}

func (n *nudgingSessions) UndeliveredSandboxActions(context.Context, int) ([]agentstore.SandboxActionEnd, error) {
	n.passes.Add(1)
	return nil, nil
}

func (n *nudgingSessions) SandboxActionNudges(_ context.Context, _ string, _ *slog.Logger) (<-chan string, error) {
	return n.nudges, nil
}

func TestSandboxActionEndDeliversAtOnce(t *testing.T) {
	sessions := &nudgingSessions{fakeBrowserSessions: &fakeBrowserSessions{}, nudges: make(chan string, 8)}
	h := &agents.Handler{BrowserSessions: sessions, SandboxActionInterval: time.Hour}
	// A burst of ends queued before the loop reads them costs one pass.
	for range 5 {
		sessions.nudges <- "11111111-1111-1111-1111-111111111111"
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		agents.RunSandboxActionCallbacks(h, ctx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	deadline := time.Now().Add(5 * time.Second)
	for sessions.passes.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("an end notification did not start a delivery pass")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// A closed notification stream leaves the loop on its poll.
	close(sessions.nudges)
	time.Sleep(50 * time.Millisecond)
	if n := sessions.passes.Load(); n != 1 {
		t.Fatalf("%d delivery passes, want 1", n)
	}
}
