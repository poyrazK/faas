// adr: 20261223080000
package fcvm

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// Restoring and saving a workspace never eat into the time a run has to stop
// and report its result.
func TestAgentRunExchangeTimeoutCoversTheWorkspace(t *testing.T) {
	req := agentrunproto.Request{TimeoutSec: 300}
	plain := agentRunExchangeTimeout(req)
	if plain != 300*time.Second+agentRunExchangeSlack {
		t.Errorf("a run without a workspace has %v", plain)
	}
	req.Restore, req.KeepWorkspace = &agentrunproto.Checkout{}, &agentrunproto.KeepWorkspace{}
	if extra := agentRunExchangeTimeout(req) - plain; extra != (api.AgentRunWorkspaceRestoreSec+api.AgentRunWorkspaceSaveSec)*time.Second {
		t.Errorf("a follow-up that keeps its workspace has %v more", extra)
	}
}
