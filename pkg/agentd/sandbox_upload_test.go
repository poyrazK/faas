// adr: 20270101090000 §3 — a session with a limit runs only where the node
// says it holds the limit, and what the node counts is stored.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxUploadLimit(t *testing.T) {
	for _, tc := range []struct{ script, state, outcome string }{
		{"upload", agentstore.SandboxReady, ""},
		{"", agentstore.SandboxFailed, "upload_limit_unavailable"},
	} {
		t.Run("script="+tc.script, func(t *testing.T) {
			_, store := openStore(t)
			sb, err := store.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral",
				Preset: "codex", RAMMB: 1024, NetworkMode: "web", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100, UploadLimitMB: 2})
			if err != nil {
				t.Fatal(err)
			}
			fake := &fakeSandboxSchedd{scripts: map[string]string{sb.ID: tc.script}}
			done := holdSandbox(t, newSandboxes(t, store, fake, agentd.SandboxConfig{}))
			if tc.outcome == "" {
				waitFor(t, "the count", func() bool {
					got := sandboxState(t, store, sb.ID)
					return got.State == agentstore.SandboxReady && got.UploadSentBytes == 2<<20 && got.UploadLimitReachedAt != nil
				})
				if _, err := store.CloseSandbox(context.Background(), account, sb.ID); err != nil {
					t.Fatal(err)
				}
			}
			if !<-done {
				t.Fatal("nothing was claimed")
			}
			if got := sandboxState(t, store, sb.ID); tc.outcome != "" && (got.State != tc.state || got.OutcomeCode != tc.outcome) {
				t.Fatalf("session = %s %q", got.State, got.OutcomeCode)
			}
			if start := fake.starts[0]; !start.GetUploadReport() || start.GetUploadLimitBytes() != 2<<20 {
				t.Fatalf("start asks for the count %v, limit %d", start.GetUploadReport(), start.GetUploadLimitBytes())
			}
		})
	}
}
