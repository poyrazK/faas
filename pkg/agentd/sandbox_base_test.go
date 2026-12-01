package agentd_test

// adr: 20261128180407 amendment 2 — an ubuntu preset session asks schedd for
// the Ubuntu base, and agentd fails it when schedd boots it without echoing
// that base (a schedd from before bases boots the agent base).

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxBaseFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		script, state, outcome string
	}{
		{"", agentstore.SandboxReady, ""},
		{"old-schedd", agentstore.SandboxFailed, "base_unsupported"},
	} {
		t.Run("script="+tc.script, func(t *testing.T) {
			_, store := openStore(t)
			sb, err := store.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral",
				Preset: "ubuntu", RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
			if err != nil {
				t.Fatal(err)
			}
			fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: tc.script}}
			done := holdSandbox(t, newSandboxes(t, store, fake, agentd.SandboxConfig{}))
			if tc.state == agentstore.SandboxReady {
				waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
				if _, err := store.CloseSandbox(context.Background(), account, sb.ID); err != nil {
					t.Fatal(err)
				}
			}
			if !<-done {
				t.Fatal("nothing was claimed")
			}
			if tc.outcome != "" {
				if got := sandboxState(t, store, sb.ID); got.State != tc.state || got.OutcomeCode != tc.outcome {
					t.Fatalf("session = %s %q", got.State, got.OutcomeCode)
				}
			}
			if start := fake.starts[0]; start.GetBase() != "ubuntu" || start.GetImageKey() != "" {
				t.Fatalf("start = %v", start)
			}
		})
	}
}
