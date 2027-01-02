package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

func egressAgentWake(id string, egress *AgentRunEgress) AgentRunWakeRequest {
	return AgentRunWakeRequest{Instance: id, AccountID: "acct", Plan: api.PlanPro, BaseKey: "base/agent-base-amd64.ext4",
		LayerKey: "layer/agent.ext4", VcpuCount: 1, MemSizeMiB: 1024, CPUMillicores: 1000, Egress: egress}
}

// adr: 20261226200000 §6 — a run with named hosts gets a web session's
// network with those names as its policy; a run without them has no network
// device.
func TestAgentRunReachesOnlyItsNames(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	run, vmm := &fakeInputRunner{}, &fakeVMM{}
	m := newTestManager(run, vmm)
	inst, err := m.WakeAgentRun(t.Context(), egressAgentWake("agent-net", &AgentRunEgress{Allow: []string{"api.example.com"}}))
	if err != nil {
		t.Fatalf("WakeAgentRun: %v", err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "agent-net") })
	if inst.Lease.Networkless || !inst.Net.SandboxWeb || !inst.Net.DNSGated || !slices.Equal(inst.Net.EgressPorts, []uint16{80, 443}) || inst.agentRunTrust != nil {
		t.Fatalf("network = %+v (networkless %t, trust %v)", inst.Net, inst.Lease.Networkless, inst.agentRunTrust)
	}
	vmm.mu.Lock()
	spec := vmm.coldBootSpecs[len(vmm.coldBootSpecs)-1]
	vmm.mu.Unlock()
	if err := spec.Validate(); err != nil || spec.Tap == "" || !spec.AgentInput || !spec.ExecutionGuest || spec.ServiceDiscoveryIP == "" {
		t.Fatalf("cold boot spec = %+v, %v", spec, err)
	}
	grant := func(name string) error {
		return m.AllowResolvedEgressNamed(t.Context(), inst.Net.HostIP, resolvedOwner(t, m, inst.Net.HostIP), name,
			[]netip.Addr{netip.MustParseAddr("198.51.100.30")}, time.Minute, 0)
	}
	if err := grant("attacker.net"); ResolvedEgressRefusal(err) == "" {
		t.Fatalf("another host: %v; want the policy's refusal", err)
	}
	if err := grant("api.example.com"); err != nil {
		t.Fatalf("the named host was not opened: %v", err)
	}

	plain, err := m.WakeAgentRun(t.Context(), egressAgentWake("agent-plain", nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "agent-plain") })
	if !plain.Lease.Networkless || plain.Net.SandboxWeb {
		t.Fatalf("a run without egress got a network: %+v", plain.Net)
	}
}

// adr: 20261226200000 §6 — the proxy gets the values and the guest only the CA
// certificate and the placeholders, whatever the caller put in the request. A
// node that cannot broker them does not boot the run.
func TestAgentRunSecretsStayOutsideTheGuest(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const set, placeholder = "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61", "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	caCert, caKey, err := agentproxy.NewSessionCA(set, []string{"api.example.com"}, time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(api.SandboxCredentialsSealed{CACertPEM: caCert, CAKeyPEM: caKey, Credentials: []api.SandboxSealedCredential{
		{Env: "API_KEY", Placeholder: placeholder, Value: "live-value-1", Hosts: []string{"api.example.com"}}}})
	blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	egress := &AgentRunEgress{Allow: []string{"api.example.com"}, CredentialsSealed: blob, CredentialSet: set}

	bare := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	bare.SetHostIdentities([]*agekey.Identity{fleet})
	if _, err := bare.WakeAgentRun(t.Context(), egressAgentWake("agent-bare", egress)); !errors.Is(err, ErrCredentialBrokerUnsupported) {
		t.Fatalf("a node without the proxy: %v", err)
	}

	m, _, _, _, _ := agentEgressTestManager(t, "10.78.8.0/22")
	proxy := &fakeAgentProxy{unregistered: make(chan netip.Addr, 2)}
	withAgentProxy(t, m, proxy)
	m.SetHostIdentities([]*agekey.Identity{fleet})
	other := *egress
	other.CredentialSet = "5f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61"
	if _, err := m.WakeAgentRun(t.Context(), egressAgentWake("agent-other", &other)); !errors.Is(err, ErrCredentialBrokerUnsupported) {
		t.Fatalf("another set's secrets: %v", err)
	}
	inst, err := m.WakeAgentRun(t.Context(), egressAgentWake("agent-secret", egress))
	if err != nil {
		t.Fatal(err)
	}
	proxy.mu.Lock()
	calls := strings.Join(proxy.calls, "\n")
	proxy.mu.Unlock()
	if !strings.Contains(calls, "acct agent-secret brokering 1") {
		t.Fatalf("proxy calls %q", calls)
	}

	var got agentrunproto.Request
	guest := &agentRunTestVMM{fakeVMM: &fakeVMM{}, handler: func(_ context.Context, req agentrunproto.Request, _, _ io.Writer, _ <-chan struct{}) (agentrunproto.Result, error) {
		got = req
		return agentrunproto.Result{Status: agentrunproto.StatusSucceeded}, nil
	}}
	runner := agentRunTestManager(t, guest, &Instance{ExecutionOnly: true, AgentRunOnly: true, agentRunTrust: inst.agentRunTrust})
	req := agentRunTestRequest()
	req.EgressTrust = &agentrunproto.EgressTrust{CA: "another", Env: map[string]string{"X": placeholder}}
	if _, _, err := runner.RunAgent(context.Background(), "agent-vm-1", req, nil, nil); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(got)
	if got.EgressTrust == nil || got.EgressTrust.CA != caCert || len(got.EgressTrust.Env) != 1 || got.EgressTrust.Env["API_KEY"] != placeholder ||
		strings.Contains(string(body), "live-value-1") || strings.Contains(string(body), "PRIVATE KEY") {
		t.Fatalf("the guest got %s", body)
	}
}

// adr: 20261226200000 §6 — a run whose secrets are all exposed gets the values
// in its process and no network device, on a node without a broker too; and
// what the run writes has them replaced. A session never gets such a value.
func TestAgentRunExposedSecrets(t *testing.T) {
	fleet, err := agekey.GenerateClassicIdentity()
	if err != nil {
		t.Fatal(err)
	}
	const set, value = "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61", "postgres://app:p\"w@db.example.com:5432/x"
	plain, _ := json.Marshal(api.SandboxCredentialsSealed{Exposed: []api.SandboxExposedValue{{Env: "DATABASE_URL", Value: value}}})
	blob, err := secretbox.SealBytes(fleet.Recipient(), api.SandboxCredentialsNamespace(set), plain, api.SandboxCredentialsSealedPlainMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	m := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	m.SetHostIdentities([]*agekey.Identity{fleet})
	if _, err := m.openSandboxCredentials(SandboxWakeRequest{Network: api.SandboxNetworkWeb, CredentialsSealed: blob, CredentialsSet: set}); !errors.Is(err, ErrCredentialBrokerUnsupported) {
		t.Fatalf("a session took an exposed value: %v", err)
	}
	inst, err := m.WakeAgentRun(t.Context(), egressAgentWake("agent-exposed", &AgentRunEgress{CredentialsSealed: blob, CredentialSet: set}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "agent-exposed") })
	if !inst.Lease.Networkless || inst.agentRunTrust != nil || inst.agentRunSecrets["DATABASE_URL"] != value {
		t.Fatalf("networkless %t, trust %v, %d secrets", inst.Lease.Networkless, inst.agentRunTrust, len(inst.agentRunSecrets))
	}

	escaped, _ := json.Marshal(value)
	var got agentrunproto.Request
	guest := &agentRunTestVMM{fakeVMM: &fakeVMM{}, handler: func(_ context.Context, req agentrunproto.Request, stdout, stderr io.Writer, _ <-chan struct{}) (agentrunproto.Result, error) {
		got = req
		_, _ = io.WriteString(stdout, "url "+value[:12])
		_, _ = io.WriteString(stdout, value[12:]+" end\n")
		_, _ = io.WriteString(stderr, "cut "+value[:20])
		return agentrunproto.Result{Status: agentrunproto.StatusSucceeded, Result: json.RawMessage(`{"n":12345678901234567890,"url":` + string(escaped) + `}`),
			Files: []agentrunproto.OutputFile{agentrunproto.NewOutputFile("notes.txt", []byte("a "+value+" b "+string(escaped)))}}, nil
	}}
	runner := agentRunTestManager(t, guest, &Instance{ExecutionOnly: true, AgentRunOnly: true, agentRunSecrets: inst.agentRunSecrets})
	req := agentRunTestRequest()
	req.SecretEnv = map[string]string{"OTHER": "from the caller"}
	streamed := map[string]string{}
	result, _, err := runner.RunAgent(context.Background(), "agent-vm-1", req, func(_ context.Context, stream string, chunk []byte) error {
		streamed[stream] += string(chunk)
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.SecretEnv) != 1 || got.SecretEnv["DATABASE_URL"] != value {
		t.Fatalf("the guest got %v", got.SecretEnv)
	}
	if streamed["stdout"] != "url *** end\n" || streamed["stderr"] != "cut ***" || string(result.Stdout) != "url *** end\n" || string(result.Stderr) != "cut ***" {
		t.Errorf("log %q, stdout %q, stderr %q", streamed, result.Stdout, result.Stderr)
	}
	if string(result.Result) != `{"n":12345678901234567890,"url":"***"}` || string(result.Files[0].Content) != `a *** b "***"` || result.Validate(req) != nil {
		t.Errorf("result %s, file %q, %v", result.Result, result.Files[0].Content, result.Validate(req))
	}
}

func TestAgentRunEgressIsRefused(t *testing.T) {
	withTenantEgressGateway(t, "wg-tenant")
	m := newTestManager(&fakeInputRunner{}, &fakeVMM{})
	for name, edit := range map[string]func(*AgentRunWakeRequest){
		"no names":        func(r *AgentRunWakeRequest) { r.Egress.Allow = nil },
		"a snapshot":      func(r *AgentRunWakeRequest) { r.Snapshot = &Snapshot{Networkless: true} },
		"a pause delay":   func(r *AgentRunWakeRequest) { r.ModelWaitPauseAfter = time.Second },
		"a set alone":     func(r *AgentRunWakeRequest) { r.Egress.CredentialSet = "4f0c8a52-6a8e-4f2e-9a43-1d2c3b4a5f61" },
		"secrets, no set": func(r *AgentRunWakeRequest) { r.Egress.CredentialsSealed = []byte("x") },
	} {
		req := egressAgentWake("agent-refused", &AgentRunEgress{Allow: []string{"api.example.com"}})
		edit(&req)
		if _, err := m.WakeAgentRun(t.Context(), req); err == nil {
			t.Errorf("%s: the wake was admitted", name)
		}
	}
}
