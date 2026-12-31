package agentd_test

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	secretdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/secretd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeRunSecrets struct {
	asked []*secretdpb.SealAgentRunCredentialsRequest
	resp  *secretdpb.SealAgentRunCredentialsResponse
	err   error
}

func (f *fakeRunSecrets) SealAgentRunCredentials(_ context.Context, in *secretdpb.SealAgentRunCredentialsRequest, _ ...grpc.CallOption) (*secretdpb.SealAgentRunCredentialsResponse, error) {
	f.asked = append(f.asked, in)
	return f.resp, f.err
}

// adr: 20261226200000 §6 — a run starts with the names its version lists and
// the bundle secretd sealed for it; without its secrets it does not start.
func TestRunWithNetworkAndSecrets(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	queue := func(name string, egress *api.AgentEgress) string {
		t.Helper()
		spec := agentstore.VersionSpec{Harness: agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{name, "{prompt}"}},
			PromptTemplate: "{{prompt}}", RAMMB: 1024, TimeoutSec: 60, Egress: egress}
		if _, _, err := store.CreateAgent(ctx, account, name, "", spec, 10); err != nil {
			t.Fatal(err)
		}
		prompt := "be brief"
		run, _, err := store.AdmitRun(ctx, agentstore.Admission{AccountID: account, Agent: name, Trigger: "api", Prompt: &prompt,
			Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	secret := &api.AgentEgress{AppID: account, Allow: []string{"docs.example.com"}, Secrets: []api.AgentSecret{{Env: "API_KEY",
		From: api.SandboxCredentialSecret{Group: "payments", Key: "API_KEY"}, Hosts: []string{"api.example.com"}}}}

	fake := &fakeSchedd{}
	id := queue("ok-plain", nil)
	if claimed, err := newAgentd(t, store, fake).ClaimOnce(ctx); err != nil || !claimed || fake.start.GetEgress() != nil {
		t.Fatalf("a run without settings: %v %v, egress %v", claimed, err, fake.start.GetEgress())
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded {
		t.Fatalf("run %+v", run)
	}

	fake = &fakeSchedd{}
	queue("ok-names", &api.AgentEgress{Allow: []string{"docs.example.com"}})
	if claimed, err := newAgentd(t, store, fake).ClaimOnce(ctx); err != nil || !claimed || len(fake.start.GetEgress().GetAllow()) != 1 || fake.start.GetEgress().GetCredentialSet() != "" {
		t.Fatalf("a run with names only: %v %v %v", claimed, err, fake.start.GetEgress())
	}

	fake = &fakeSchedd{}
	secrets := &fakeRunSecrets{resp: &secretdpb.SealAgentRunCredentialsResponse{Sealed: []byte("sealed"), CredentialSet: "set-1", Missing: []string{"API_KEY"}}}
	id = queue("ok-secret", secret)
	if claimed, err := newAgentd(t, store, fake).WithRunSecrets(secrets).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	e := fake.start.GetEgress()
	if len(secrets.asked) != 1 || secrets.asked[0].GetRunId() != id || secrets.asked[0].GetLeaseToken() != fake.start.GetRelay().GetLeaseToken() ||
		strings.Join(e.GetAllow(), " ") != "api.example.com docs.example.com" || string(e.GetCredentialsSealed()) != "sealed" || e.GetCredentialSet() != "set-1" {
		t.Fatalf("asked %v, egress %v", secrets.asked, e)
	}
	var log string
	if err := pool.QueryRow(ctx, `SELECT log_tail FROM agent_run_outputs WHERE run_id=$1`, id).Scan(&log); err != nil || !strings.Contains(log, "no value for API_KEY") {
		t.Fatalf("log %q %v; want a note about the missing value", log, err)
	}

	exposed := &api.AgentEgress{AppID: account, Secrets: []api.AgentSecret{{Env: "DATABASE_URL",
		From: api.SandboxCredentialSecret{Group: "payments", Key: "DB"}, Exposed: true}}}
	fake = &fakeSchedd{}
	queue("ok-exposed", exposed)
	replica := newAgentd(t, store, fake).WithRunSecrets(&fakeRunSecrets{resp: &secretdpb.SealAgentRunCredentialsResponse{Sealed: []byte("sealed"), CredentialSet: "set-2"}})
	if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed || len(fake.start.GetEgress().GetAllow()) != 0 || fake.start.GetEgress().GetCredentialSet() != "set-2" {
		t.Fatalf("exposed secrets alone: %v %v %v", claimed, err, fake.start.GetEgress())
	}
	fake = &fakeSchedd{}
	id = queue("ok-exposed-test", exposed)
	replica = newAgentd(t, store, fake).WithRunSecrets(&fakeRunSecrets{resp: &secretdpb.SealAgentRunCredentialsResponse{Missing: []string{"DATABASE_URL"}}})
	if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed || fake.start == nil || fake.start.GetEgress() != nil {
		t.Fatalf("an exposed secret without a value: %v %v %v", claimed, err, fake.start.GetEgress())
	}

	for name, tc := range map[string]struct {
		secrets agentstoreSecrets
		state   string
	}{
		"ok-off":      {nil, agentstore.StateFailed},
		"ok-unlinked": {&fakeRunSecrets{err: status.Error(codes.FailedPrecondition, "secret payments/API_KEY is missing")}, agentstore.StateFailed},
		"ok-down":     {&fakeRunSecrets{err: status.Error(codes.Unavailable, "down")}, agentstore.StateQueued},
	} {
		fake = &fakeSchedd{}
		id = queue(name, secret)
		replica := newAgentd(t, store, fake)
		if tc.secrets != nil {
			replica.WithRunSecrets(tc.secrets)
		}
		if claimed, err := replica.ClaimOnce(ctx); err != nil || !claimed {
			t.Fatalf("%s: claim %v %v", name, claimed, err)
		}
		run := runState(t, store, id)
		if run.State != tc.state || fake.start != nil || tc.state == agentstore.StateFailed && run.OutcomeCode != "secrets_unavailable" {
			t.Fatalf("%s: run %+v, start %v", name, run, fake.start)
		}
		if tc.state == agentstore.StateQueued {
			return
		}
	}
}

type agentstoreSecrets interface {
	SealAgentRunCredentials(context.Context, *secretdpb.SealAgentRunCredentialsRequest, ...grpc.CallOption) (*secretdpb.SealAgentRunCredentialsResponse, error)
}
