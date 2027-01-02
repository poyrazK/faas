package fcvm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

var (
	// ErrAgentRunNotConfigured means this vmmd's VMM cannot dial an agent
	// run guest.
	ErrAgentRunNotConfigured = errors.New("fcvm: agent runs are not configured")
	// ErrAgentRunInstanceNotFound is returned before any run payload is sent
	// when the instance is not a live agent run VM on this node.
	ErrAgentRunInstanceNotFound = errors.New("fcvm: agent run instance is not live")
)

const (
	// agentRunDialWindow covers a cold boot of the agent base: Wake returns
	// once Firecracker is up, before guest-init listens.
	agentRunDialWindow = 30 * time.Second
	// agentRunExchangeSlack bounds the exchange past the run's own timeout:
	// the stop grace, output collection and the result frame.
	agentRunExchangeSlack  = time.Duration(api.AgentRunStopGraceSec)*2*time.Second + 30*time.Second
	agentRunDestroyTimeout = 10 * time.Second
)

// agentRunExchangeTimeout bounds one run's exchange. Restoring and saving a
// workspace have their own time in the guest (ADR-20261223080000), so
// neither can cost the run its result.
func agentRunExchangeTimeout(req agentrunproto.Request) time.Duration {
	d := time.Duration(req.TimeoutSec)*time.Second + agentRunExchangeSlack
	if req.Restore != nil {
		d += api.AgentRunWorkspaceRestoreSec * time.Second
	}
	if req.KeepWorkspace != nil {
		d += api.AgentRunWorkspaceSaveSec * time.Second
	}
	if req.Checkpoints != nil { // the first one, and sending the last ones
		d += 2 * api.AgentRunWorkspaceSaveSec * time.Second
	}
	return d
}

// AgentRunWakeRequest is the machine for one agent run (ADR-20261027090010 §6): the
// agent-base drive0, the platform agent layer (drive1) that holds
// /etc/faas/agent.json, and the size admission chose. Command, prompt and
// inputs are deliberately absent; they cross later, in RunAgent.
type AgentRunWakeRequest struct {
	Instance      string
	AccountID     string
	Plan          api.Plan
	BaseKey       string
	LayerKey      string
	VcpuCount     int
	MemSizeMiB    int
	CPUMillicores int
	// Relay binds the VM's outbound relay to the run; nil leaves the relay
	// closed.
	Relay *AgentRunRelay
	// InputKey is the storage key of the run's input drive, the checkout
	// image agentd prepared (ADR-20261027090010 §3); empty: the drive holds zeros.
	InputKey string
	// ContextSrcKey and ContextDepsKey are the storage keys of the run's
	// context images (ADR-20261027090019 §3); empty: none. A run with a
	// context cold boots: Snapshot is ignored until the warm path is proven.
	ContextSrcKey  string
	ContextDepsKey string
	// ContextPkgKey is the context's package image (ADR-20261218233807 §2).
	ContextPkgKey string
	// SetupKey is the storage key of the run's setup image (ADR-20261231150500
	// §5), attached read-only after the input drive; empty: none. It cold boots.
	SetupKey string
	// ImageKey boots the agent's own image, a full root filesystem, as drive1
	// in place of LayerKey (ADR-20261223120000 §6). vmmd stages
	// /etc/faas/agent.json on the VM's private copy, so the customer's image
	// is never changed. It cold boots.
	ImageKey string
	// Snapshot is the preset snapshot to restore, from
	// CaptureAgentRunSnapshot; nil, unusable or failing: a cold boot.
	Snapshot *Snapshot
	// ModelWaitPauseAfter is the run's model-wait pause delay
	// (ADR-20261027090012): with vmmd's agent_wait_pause on, the VM is paused
	// once it has waited this long on the relay and nothing else. Zero keeps
	// it running.
	ModelWaitPauseAfter time.Duration
	// Egress gives the run a network (ADR-20261226200000 §6); nil: the VM has
	// no network device. Such a run cold boots and is never paused.
	Egress *AgentRunEgress
	// Deadline is the seller's timeout when it is below the request's
	// timeout_sec, which is then only the guest's ceiling
	// (ADR-20261027090016 amendment 3). vmmd stops the run at Deadline plus
	// the credit ExtendAgentRun grants. Zero: the request's timeout.
	Deadline time.Duration
}

// AgentRunEgress is what a run may reach: a web-mode sandbox session's network
// with Allow as its policy, and the secrets secretd sealed for the run. Allow
// is empty for a run whose secrets are all exposed and that has no network.
type AgentRunEgress struct {
	Allow             []string
	CredentialsSealed []byte
	CredentialSet     string
}

// agentRunManifest is guest-init's agent.json, the marker the platform agent
// layer carries.
const agentRunManifest = `{"kind":"agent","version":1}`

// AgentRunRelay is the agent run principal of a run VM's relay (ADR-20261027090010
// §7, ADR-20261027090016). It is host-only: vmmd mints the relay assertion from it,
// and it never reaches guest-visible state.
type AgentRunRelay struct {
	RunID        string
	LeaseToken   string
	TenantID     string
	AgentID      string
	AgentVersion int
}

// Valid reports whether every identifier is well formed.
func (r AgentRunRelay) Valid() bool {
	for _, id := range []string{r.RunID, r.LeaseToken, r.AgentID} {
		if _, err := uuid.Parse(id); err != nil {
			return false
		}
	}
	if r.TenantID != "" {
		if _, err := uuid.Parse(r.TenantID); err != nil {
			return false
		}
	}
	return r.AgentVersion >= 1
}

// WakeAgentRun cold-boots one disposable agent run VM. It uses the
// execution-only path: a fresh jail, cgroup and lease, no app readiness probe,
// and no network unless the run has Egress. The run's model calls use the
// vsock relay (rollout step 7), never a TAP.
func (m *Manager) WakeAgentRun(ctx context.Context, req AgentRunWakeRequest) (*Instance, error) {
	if m == nil || m.vmm == nil {
		return nil, ErrAgentRunNotConfigured
	}
	if req.Instance == "" || req.AccountID == "" || !req.Plan.Valid() || req.BaseKey == "" || req.LayerKey == "" ||
		req.VcpuCount <= 0 || req.MemSizeMiB <= 0 || req.CPUMillicores <= 0 {
		return nil, errors.New("fcvm: incomplete agent run wake request")
	}
	if req.ModelWaitPauseAfter < 0 || req.ModelWaitPauseAfter > api.AgentWaitPauseAfterMaxMillis*time.Millisecond {
		return nil, errors.New("fcvm: agent run model-wait pause delay is out of range")
	}
	if req.Snapshot != nil && !req.Snapshot.Networkless {
		return nil, errors.New("fcvm: an agent run restores only a networkless snapshot")
	}
	if req.Deadline < 0 || req.Deadline > agentrunproto.MaxTimeoutSec*time.Second {
		return nil, errors.New("fcvm: agent run deadline is out of range")
	}
	if (req.ContextDepsKey != "" || req.ContextPkgKey != "") && req.ContextSrcKey == "" {
		return nil, errors.New("fcvm: an agent run's context dependency or package image needs its source image")
	}
	if req.SetupKey != "" && (req.ContextSrcKey != "" || req.InputKey == "") {
		return nil, errors.New("fcvm: an agent run's setup image needs a checkout and no context")
	}
	if req.SetupKey != "" {
		req.Snapshot = nil // a preset snapshot has no setup drive
	}
	if req.ContextSrcKey != "" {
		// Preset snapshots carry no context drives yet (ADR-20261027090019
		// §3): a run with a context cold boots (ADR-005).
		req.Snapshot = nil
	}
	network, allow, creds, err := m.agentRunEgress(req)
	if err != nil {
		return nil, err
	}
	var broker *agentproxy.BrokerSpec
	if creds != nil {
		broker = creds.broker
	}
	layer, manifest := req.LayerKey, ""
	if req.ImageKey != "" {
		if req.Snapshot != nil {
			return nil, errors.New("fcvm: an agent run from an image of its own cold boots")
		}
		layer, manifest = req.ImageKey, agentRunManifest
	}
	var relay *AgentRunRelay
	if req.Relay != nil {
		if !req.Relay.Valid() {
			return nil, errors.New("fcvm: agent run relay identity is malformed")
		}
		copied := *req.Relay
		relay = &copied
	}
	inst, err := m.Wake(ctx, WakeRequest{
		Instance: req.Instance, ExecutionOnly: true, agentRunOnly: true, agentRunRelay: relay, agentRunInputKey: req.InputKey,
		agentRunContextSrcKey: req.ContextSrcKey, agentRunContextDepsKey: req.ContextDepsKey, agentRunContextPkgKey: req.ContextPkgKey,
		agentRunSetupKey:       req.SetupKey,
		agentRunWaitPauseAfter: req.ModelWaitPauseAfter, agentRunManifest: manifest,
		sandboxNetwork: network, sandboxEgressAllow: allow, sandboxBroker: broker,
		AccountID: req.AccountID, Plan: req.Plan,
		BaseKey: req.BaseKey, LayerKey: layer, VcpuCount: req.VcpuCount, MemSizeMiB: req.MemSizeMiB,
		CPUMillicores: req.CPUMillicores, Snapshot: req.Snapshot,
		sandboxLayerBytes: agentRunDiskBytes(req.Plan, req.ImageKey != ""),
	})
	if err != nil {
		return nil, err
	}
	if inst == nil || !inst.ExecutionOnly || !inst.AgentRunOnly || !executionNetworkIs(inst, network != "") {
		destroyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentRunDestroyTimeout)
		defer cancel()
		return nil, errors.Join(errors.New("fcvm: agent run wake did not produce an agent VM with the requested network"), m.Destroy(destroyCtx, req.Instance))
	}
	m.mu.Lock()
	inst.AgentRunDeadline = req.Deadline
	inst.agentRunTrust = agentRunTrust(creds)
	if creds != nil {
		inst.agentRunSecrets = creds.exposed
	}
	m.mu.Unlock()
	return inst, nil
}

// agentRunEgress is the network a run boots with, and its opened secrets. A
// run without Egress gets neither.
func (m *Manager) agentRunEgress(req AgentRunWakeRequest) (network string, allow []string, creds *sandboxCredentials, err error) {
	e := req.Egress
	if e == nil {
		return "", nil, nil, nil
	}
	if req.Snapshot != nil || req.ModelWaitPauseAfter != 0 {
		return "", nil, nil, errors.New("fcvm: an agent run with a network or secrets cold boots and is never paused")
	}
	creds, err = m.openSandboxCredentials(SandboxWakeRequest{agentRun: true, Network: api.SandboxNetworkWeb,
		CredentialsSealed: e.CredentialsSealed, CredentialsSet: e.CredentialSet})
	if err != nil {
		return "", nil, nil, err
	}
	if len(e.Allow) == 0 {
		// An empty policy would open every public name, so such a run has no
		// network device.
		if creds == nil || creds.broker != nil {
			return "", nil, nil, errors.New("fcvm: an agent run's network needs its domain names")
		}
		return "", nil, creds, nil
	}
	return api.SandboxNetworkWeb, e.Allow, creds, nil
}

// agentRunTrust is what the guest gets of the run's secrets: the broker's CA
// certificate and the placeholders.
func agentRunTrust(creds *sandboxCredentials) *agentrunproto.EgressTrust {
	if creds == nil || creds.broker == nil {
		return nil
	}
	return &agentrunproto.EgressTrust{CA: creds.caPEM, Env: creds.env}
}

// agentRunDiskBytes is a run's drive1 size (ADR-20261027090010 amendment 3).
// guest-init grows the filesystem to it before it reports ready, so a preset
// snapshot holds the grown disk and its restores need no rescan. An image of
// the agent's own fills part of drive1, so its cap comes on top.
func agentRunDiskBytes(plan api.Plan, ownImage bool) int64 {
	mb := int64(api.AgentRunDiskMB)
	if ownImage {
		mb += int64(api.AgentImageLayerMaxMB[plan.PlanIndex()])
	}
	return mb << 20
}

// AgentRunDialer is implemented by JailerVMM.
type AgentRunDialer interface {
	DialAgentRun(context.Context, Lease) (net.Conn, error)
}

// RunAgent sends one run to a VM WakeAgentRun booted, streams its output to
// receive, and destroys the VM on every path, so a run never outlives its
// result (a parked app consumes zero resources; a finished run, too).
// Closing cancel asks the guest to stop the harness. Once the VM was found,
// the run's measured usage (ADR-20261027090011) comes back on every path,
// with or without an error; it is nil when the VMM cannot measure it.
func (m *Manager) RunAgent(ctx context.Context, instance string, req agentrunproto.Request, receive agentrunproto.OutputReceiver, cancel <-chan struct{}) (agentrunproto.Result, *AgentRunUsage, error) {
	if err := req.Validate(); err != nil {
		return agentrunproto.Result{}, nil, err
	}
	if m == nil || m.vmm == nil {
		return agentrunproto.Result{}, nil, ErrAgentRunNotConfigured
	}
	m.mu.Lock()
	inst, ok := m.live[instance]
	var deadline time.Duration
	if ok && inst != nil {
		deadline = inst.AgentRunDeadline
		// Only vmmd knows them: what the caller sent does not count.
		req.EgressTrust, req.SecretEnv = inst.agentRunTrust, inst.agentRunSecrets
	}
	m.mu.Unlock()
	if !ok || inst == nil || !inst.AgentRunOnly {
		return agentrunproto.Result{}, nil, ErrAgentRunInstanceNotFound
	}
	defer func() {
		destroyCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), agentRunDestroyTimeout)
		defer stop()
		_ = m.Destroy(destroyCtx, instance)
	}()
	// The last sample is taken before the deferred destroy.
	stopUsage := m.agentUsageRun(instance, inst)
	cancel, timedOut, stopDeadline := m.agentDeadlineRun(instance, deadline, time.Duration(req.TimeoutSec)*time.Second, cancel)
	result, err := m.agentRunExchange(ctx, instance, inst, req, receive, cancel)
	stopDeadline()
	if err == nil && timedOut() && result.Status == agentrunproto.StatusCancelled {
		// The guest saw a cancel frame; the run reached its deadline.
		result.Status = agentrunproto.StatusTimedOut
	}
	return result, stopUsage(), err
}

func (m *Manager) agentRunExchange(ctx context.Context, instance string, inst *Instance, req agentrunproto.Request,
	receive agentrunproto.OutputReceiver, cancel <-chan struct{}) (agentrunproto.Result, error) {
	dialer, ok := m.vmm.(AgentRunDialer)
	if !ok {
		return agentrunproto.Result{}, ErrAgentRunNotConfigured
	}
	runCtx, stop := context.WithTimeout(ctx, agentRunExchangeTimeout(req))
	defer stop()
	conn, err := dialer.DialAgentRun(runCtx, inst.Lease)
	if err != nil {
		return agentrunproto.Result{}, fmt.Errorf("fcvm: dial agent run: %w", err)
	}
	defer func() { _ = conn.Close() }()
	mask := newAgentSecretMask(req.SecretEnv)
	receive, flush := mask.receiver(receive)
	// ADR-20261027090012: the VM may be paused while it waits on the model.
	receive, cancel, stopWait := m.agentWaitRun(runCtx, instance, inst, time.Duration(req.TimeoutSec)*time.Second, receive, cancel)
	defer stopWait()
	result, err := agentrunproto.Run(runCtx, conn, req, receive, cancel)
	if flushErr := flush(runCtx); err == nil {
		err = flushErr
	}
	if err != nil {
		return agentrunproto.Result{}, fmt.Errorf("fcvm: agent run exchange: %w", err)
	}
	return mask.result(result), nil
}

// DialAgentRun connects to the agent run listener of one live lease through
// the Firecracker vsock proxy. It never boots or restores a VM, so it cannot
// send a run's payload before the boot fence.
func (v *JailerVMM) DialAgentRun(ctx context.Context, l Lease) (net.Conn, error) {
	if v == nil || l.Instance == "" || v.chrootBase == "" || v.fcName == "" {
		return nil, errors.New("fcvm: dial agent run: vmm or lease is not configured")
	}
	deadline := time.Now().Add(agentRunDialWindow)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	lastErr := error(context.DeadlineExceeded)
	for time.Now().Before(deadline) {
		conn, err := (&net.Dialer{Timeout: executionDialTimeout}).DialContext(ctx, "unix", v.vsockUDSSock(l.Instance))
		if err == nil {
			_ = conn.SetDeadline(minTime(deadline, time.Now().Add(executionDialTimeout)))
			if err = writeExecutionConnect(conn, agentrunproto.VsockPort); err == nil {
				var ack string
				if ack, err = readConnectAck(conn); err == nil && ack == "OK" {
					_ = conn.SetDeadline(time.Time{})
					return conn, nil
				} else if err == nil {
					err = fmt.Errorf("CONNECT rejected: %q", ack)
				}
			}
			_ = conn.Close()
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(executionDialStep):
		}
	}
	return nil, fmt.Errorf("fcvm: dial agent run vsock %s: %w", v.vsockUDSSock(l.Instance), lastErr)
}

// AgentRunRelayIdentity returns the account and the run principal bound to
// an agent run VM's relay. A run without one gets no relay.
func (m *Manager) AgentRunRelayIdentity(instance string) (accountID string, relay AgentRunRelay, err error) {
	if m == nil {
		return "", AgentRunRelay{}, fmt.Errorf("fcvm: agent run relay identity %s: not authorized", instance)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || inst == nil || !inst.AgentRunOnly || inst.AgentRunRelay == nil {
		return "", AgentRunRelay{}, fmt.Errorf("fcvm: agent run relay identity %s: not authorized", instance)
	}
	return inst.AccountID, *inst.AgentRunRelay, nil
}

// ErrSandboxRelayLimited: a session opened relay connections faster than
// SandboxMCPDialsPerSecond.
var ErrSandboxRelayLimited = errors.New("fcvm: sandbox relay connections are limited")

// SandboxRelayIdentity returns the account and the sandbox session a VM was
// booted for, for one new relay connection. Any other VM has none.
func (m *Manager) SandboxRelayIdentity(instance string) (accountID, sandboxID string, err error) {
	if m == nil {
		return "", "", fmt.Errorf("fcvm: sandbox relay identity %s: not authorized", instance)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	inst, ok := m.live[instance]
	if !ok || inst == nil || inst.SandboxID == "" || inst.AccountID == "" {
		return "", "", fmt.Errorf("fcvm: sandbox relay identity %s: not authorized", instance)
	}
	if cli := inst.Lease.sandboxCLI; cli == nil || !cli.mcpDials.Allow() {
		return "", "", ErrSandboxRelayLimited
	}
	return inst.AccountID, inst.SandboxID, nil
}
