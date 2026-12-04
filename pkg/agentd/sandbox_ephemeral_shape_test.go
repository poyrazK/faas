package agentd_test

// adr: 20261128180407 §3 — an ephemeral session that recorded its vCPUs
// (the operator's ephemeral shape admitted them) boots with them, above the
// plan's AgentRunVCPUMax; one that recorded none keeps the plan default.

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestEphemeralSandboxBootsWithItsRecordedVCPUs(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	sb, err := store.CreateSandbox(ctx, agentstore.SandboxAdmission{AccountID: account, Kind: agentstore.SandboxEphemeral,
		Preset: "codex", RAMMB: 8192, VCPU: 4, NetworkMode: "registries", IdleTimeoutSec: 600,
		ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeSandboxSchedd{}
	done := holdSandbox(t, newSandboxes(t, store, fake, agentd.SandboxConfig{}))
	waitFor(t, "ready", func() bool { return sandboxState(t, store, sb.ID).State == agentstore.SandboxReady })
	if 4 <= api.AgentRunVCPUMax[api.PlanPro.PlanIndex()] {
		t.Fatal("the test needs vCPUs above the plan default")
	}
	if start := fake.starts[0]; start.GetPersistent() || start.GetVcpu() != 4 || start.GetRamMb() != 8192 || start.GetCpuMillicores() != 4000 {
		t.Fatalf("start = %v", start)
	}
	if _, err := store.CloseSandbox(ctx, account, sb.ID); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Fatal("nothing was claimed")
	}
}
