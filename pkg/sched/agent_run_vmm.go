package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
)

// agentRunMaxRecvBytes bounds one vmmd event: the result frame carries the
// inline result and output files (ADR-20261027090010 §3), base64 in JSON.
const agentRunMaxRecvBytes = (api.AgentRunOutputFilesMaxBytes+agentrunproto.MaxResultBytes)*4/3 + 1<<20

// AgentRunSpec is the machine for one agent run (ADR-20261027090010 §6).
type AgentRunSpec struct {
	Instance      string
	AccountID     string
	Plan          api.Plan
	BaseKey       string
	LayerKey      string
	VCPU          int
	MemSizeMiB    int
	CPUMillicores int
	Relay         *AgentRunRelay
	InputKey      string
	// ContextSrcKey and ContextDepsKey are the run's context images.
	ContextSrcKey  string
	ContextDepsKey string
	ContextPkgKey  string
	// SetupKey is the run's setup image; empty: none.
	SetupKey string
	// ImageKey is the agent's own image, booted in place of LayerKey.
	ImageKey string
	// Snapshot is the preset snapshot to restore; vmmd cold-boots when it
	// is nil, stale or fails (ADR-005).
	Snapshot *AgentRunSnapshot
	// ModelWaitPauseAfter is the model-wait pause delay (ADR-20261027090012);
	// zero keeps the VM running.
	ModelWaitPauseAfter time.Duration
	// DeadlineSec is the seller's timeout when the run's timeout_sec is a
	// guest ceiling above it (ADR-20261027090016 amendment 3); 0: none.
	DeadlineSec int
	// Egress gives the run a network; nil: none.
	Egress *AgentRunEgress
}

// AgentRunSnapshot locates a preset snapshot vmmd captured (ADR-20261027090010 §2).
type AgentRunSnapshot struct {
	StorageKey        string
	VMStateStorageKey string
	FCVersion         string
	MemBytes          int64
}

// AgentRunHooks observe a run while it streams. Booted runs once, after the
// VM is up and before the run reaches the guest; Output runs per chunk.
// Usage runs at most once, before the result or the error that ends the run.
type AgentRunHooks struct {
	Booted func(ctx context.Context, method string, bootMs int64) error
	Output agentrunproto.OutputReceiver
	Usage  func(ctx context.Context, u AgentRunUsage) error
	// Extend carries the run's total approval-wait credit to vmmd
	// (ADR-20261027090016 amendment 3). nil: no credit.
	Extend <-chan time.Duration
}

// AgentRunUsage is vmmd's measured memory of a run VM (ADR-20261027090011):
// vmmdpb.AgentRunUsage, whose comments give each field's meaning.
type AgentRunUsage struct {
	Method, Samples, ExpectedSamples                                          int
	MeasuredMillis, PausedMillis, FrozenMillis                                int64
	PrivateMBMillis, UnpausedPrivateMBMillis, BillableMBMillis, PeakPrivateMB int64
	ColdBoot, Final                                                           bool
	// Reading is a sandbox session's live stats since the last record, or nil.
	Reading *SandboxReading
}

// SandboxReading is vmmdpb.SandboxReading, whose comments give each field's
// meaning (ADR-20261226103000 §2).
type SandboxReading struct {
	At, StartedAt                 time.Time
	CPUPercent, CPUPeakPercent    float64
	VCPUs                         int
	MemoryBytes, MemoryLimitBytes int64
	DiskUsedBytes, DiskTotalBytes int64
	ReceivedBytes, SentBytes      int64
	CPUMissing, MemoryMissing     bool
}

func sandboxReadingFromProto(r *vmmdpb.SandboxReading) *SandboxReading {
	if r == nil {
		return nil
	}
	return &SandboxReading{At: r.GetAt().AsTime(), StartedAt: r.GetStartedAt().AsTime(), CPUPercent: r.GetCpuPercent(),
		CPUPeakPercent: r.GetCpuPeakPercent(), VCPUs: int(r.GetVcpus()), MemoryBytes: r.GetMemoryBytes(), MemoryLimitBytes: r.GetMemoryLimitBytes(),
		DiskUsedBytes: r.GetDiskUsedBytes(), DiskTotalBytes: r.GetDiskTotalBytes(), ReceivedBytes: r.GetReceivedBytes(), SentBytes: r.GetSentBytes(),
		CPUMissing: r.GetCpuMissing(), MemoryMissing: r.GetMemoryMissing()}
}

func agentRunUsageFromProto(u *vmmdpb.AgentRunUsage) AgentRunUsage {
	return AgentRunUsage{Method: int(u.GetMethod()), Samples: int(u.GetSamples()), ExpectedSamples: int(u.GetExpectedSamples()),
		MeasuredMillis: u.GetMeasuredMs(), PausedMillis: u.GetPausedMs(), PrivateMBMillis: u.GetPrivateMbMs(),
		UnpausedPrivateMBMillis: u.GetUnpausedPrivateMbMs(), BillableMBMillis: u.GetBillableMbMs(),
		PeakPrivateMB: u.GetPeakPrivateMb(), ColdBoot: u.GetColdBoot(), FrozenMillis: u.GetFrozenMs(), Final: u.GetFinal(),
		Reading: sandboxReadingFromProto(u.GetReading())}
}

type agentRunVMMClient interface {
	RunAgent(context.Context, AgentRunSpec, agentrunproto.Request, AgentRunHooks, <-chan struct{}) (agentrunproto.Result, error)
	CaptureAgentSnapshot(ctx context.Context, spec AgentRunSpec, namespace, captureID string) (*AgentRunSnapshot, error)
}

// CaptureAgentSnapshot asks vmmd to capture a preset snapshot of spec's
// machine. spec carries no relay, input or snapshot.
func (c *VMMClient) CaptureAgentSnapshot(ctx context.Context, spec AgentRunSpec, namespace, captureID string) (*AgentRunSnapshot, error) {
	if c == nil || c.cli == nil {
		return nil, errors.New("sched: nil vmmd agent run client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.CaptureAgentSnapshot(wire.WithCorrelationOutgoing(ctx, fields), &vmmdpb.CaptureAgentSnapshotRequest{
		Instance: spec.Instance, AccountId: spec.AccountID, Plan: string(spec.Plan), BaseKey: spec.BaseKey, LayerKey: spec.LayerKey,
		VcpuCount: int32(spec.VCPU), MemSizeMib: int32(spec.MemSizeMiB), CpuMillicores: int32(spec.CPUMillicores),
		Namespace: namespace, CaptureId: captureID,
	})
	if err != nil {
		return nil, liftErr(err)
	}
	snap := resp.GetSnapshot()
	if snap.GetStorageKey() == "" || snap.GetVmstateStorageKey() == "" || snap.GetFcVersion() == "" || snap.GetMemBytes() < 1 {
		return nil, errors.New("sched: vmmd returned an incomplete agent run snapshot")
	}
	return &AgentRunSnapshot{StorageKey: snap.GetStorageKey(), VMStateStorageKey: snap.GetVmstateStorageKey(),
		FCVersion: snap.GetFcVersion(), MemBytes: snap.GetMemBytes()}, nil
}

// RunAgent boots one agent run VM on vmmd and streams the run. Closing cancel
// sends vmmd a cancel frame; the result still follows. vmmd destroys the VM
// before it answers and when the stream breaks.
func (c *VMMClient) RunAgent(ctx context.Context, spec AgentRunSpec, run agentrunproto.Request, hooks AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error) {
	if c == nil || c.cli == nil {
		return agentrunproto.Result{}, errors.New("sched: nil vmmd agent run client")
	}
	if err := run.Validate(); err != nil {
		return agentrunproto.Result{}, err
	}
	body, err := json.Marshal(run)
	if err != nil {
		return agentrunproto.Result{}, fmt.Errorf("sched: encode agent run: %w", err)
	}
	fields, _ := wire.FromContext(ctx)
	ctx = wire.WithCorrelationOutgoing(ctx, fields)
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := c.openAgentRun(streamCtx, stop)
	if err != nil {
		return agentrunproto.Result{}, err
	}
	if err := stream.Send(&vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Start{Start: &vmmdpb.RunAgentStart{
		Instance: spec.Instance, AccountId: spec.AccountID, Plan: string(spec.Plan), BaseKey: spec.BaseKey, LayerKey: spec.LayerKey,
		VcpuCount: int32(spec.VCPU), MemSizeMib: int32(spec.MemSizeMiB), CpuMillicores: int32(spec.CPUMillicores), Run: body,
		Relay: relayToProto(spec.Relay), InputKey: spec.InputKey, Snapshot: snapshotToProto(spec.Snapshot),
		ContextSrcKey: spec.ContextSrcKey, ContextDepsKey: spec.ContextDepsKey, ContextPkgKey: spec.ContextPkgKey, SetupKey: spec.SetupKey,
		ImageKey:              spec.ImageKey,
		ModelWaitPauseAfterMs: int32(spec.ModelWaitPauseAfter / time.Millisecond), DeadlineSec: int32(spec.DeadlineSec),
		Egress: egressToProto(spec.Egress),
	}}}); err != nil {
		return agentrunproto.Result{}, liftErr(err)
	}
	if cancel != nil || hooks.Extend != nil {
		go forwardAgentRunControl(streamCtx, stream, cancel, hooks.Extend)
	}
	return receiveAgentRun(streamCtx, stream, run, spec.Egress != nil, hooks)
}

// agentRunConnectWait is how long a run waits for its node's vmmd to be
// reachable. A restarting vmmd is back within it, a dead node is not.
const agentRunConnectWait = 15 * time.Second

// openAgentRun opens the run's stream, waiting for a vmmd that restarts:
// failing at once would use up the run's one restart (ADR-20261224110000)
// before any VM booted. Only the connection is waited for; nothing is sent
// twice. stop cancels ctx.
func (c *VMMClient) openAgentRun(ctx context.Context, stop context.CancelFunc) (vmmdpb.Vmmd_RunAgentClient, error) {
	timer := time.AfterFunc(agentRunConnectWait, stop)
	stream, err := c.cli.RunAgent(ctx, grpc.MaxCallRecvMsgSize(agentRunMaxRecvBytes), grpc.WaitForReady(true))
	if !timer.Stop() {
		return nil, fmt.Errorf("sched: vmmd was not reachable within %s", agentRunConnectWait)
	}
	if err != nil {
		return nil, liftErr(err)
	}
	return stream, nil
}

// forwardAgentRunControl sends the run's cancel and credit frames to vmmd
// from one goroutine, since a stream's Sends must not overlap. Nothing is
// sent after the cancel.
func forwardAgentRunControl(ctx context.Context, stream vmmdpb.Vmmd_RunAgentClient, cancel <-chan struct{}, extend <-chan time.Duration) {
	for {
		select {
		case <-cancel:
			_ = stream.Send(&vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Cancel{Cancel: &vmmdpb.RunAgentCancel{}}})
			return
		case credit, ok := <-extend:
			if !ok {
				extend = nil
				continue
			}
			_ = stream.Send(&vmmdpb.RunAgentRequest{Frame: &vmmdpb.RunAgentRequest_Extend{Extend: &vmmdpb.RunAgentExtend{
				CreditMs: credit.Milliseconds()}}})
		case <-ctx.Done():
			return
		}
	}
}

func receiveAgentRun(ctx context.Context, stream vmmdpb.Vmmd_RunAgentClient, run agentrunproto.Request, networked bool, hooks AgentRunHooks) (agentrunproto.Result, error) {
	var stdout, stderr []byte
	var saved int64
	checkpoints := agentrunproto.CheckpointReceiver{Asked: run.Checkpoints}
	for {
		event, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return agentrunproto.Result{}, errors.New("sched: agent run stream ended before its result")
		}
		if err != nil {
			return agentrunproto.Result{}, liftErr(err)
		}
		switch {
		case event.GetBooted() != nil:
			if networked && !event.GetBooted().GetEgress() {
				// The node's vmmd predates the network of a run: end the run
				// instead of letting its tools fail one by one.
				return agentrunproto.Result{}, errors.New("sched: the node cannot give an agent run a network yet")
			}
			if hooks.Booted != nil {
				if err := hooks.Booted(ctx, event.GetBooted().GetMethod().String(), event.GetBooted().GetBootMs()); err != nil {
					return agentrunproto.Result{}, err
				}
			}
		case event.GetOutput() != nil:
			name, chunk := event.GetOutput().GetStream(), event.GetOutput().GetChunk()
			switch name {
			case agentrunproto.StreamWorkspace, agentrunproto.StreamCheckpoint, agentrunproto.StreamCheckpointData:
				if name != agentrunproto.StreamWorkspace {
					if err := checkpoints.Receive(name, chunk); err != nil {
						return agentrunproto.Result{}, err
					}
				} else if saved += int64(len(chunk)); run.KeepWorkspace == nil || saved > run.KeepWorkspace.MaxBytes {
					return agentrunproto.Result{}, agentrunproto.ErrOutputLimitExceeded
				}
				if hooks.Output != nil {
					if err := hooks.Output(ctx, name, chunk); err != nil {
						return agentrunproto.Result{}, err
					}
				}
				continue
			}
			if name != "stdout" && name != "stderr" {
				return agentrunproto.Result{}, errors.New("sched: agent run stream returned an invalid output stream")
			}
			if len(stdout)+len(stderr)+len(chunk) > run.MaxLogBytes {
				return agentrunproto.Result{}, agentrunproto.ErrOutputLimitExceeded
			}
			if name == "stdout" {
				stdout = append(stdout, chunk...)
			} else {
				stderr = append(stderr, chunk...)
			}
			if hooks.Output != nil {
				if err := hooks.Output(ctx, name, chunk); err != nil {
					return agentrunproto.Result{}, err
				}
			}
		case event.GetUsage() != nil:
			if hooks.Usage != nil {
				if err := hooks.Usage(ctx, agentRunUsageFromProto(event.GetUsage())); err != nil {
					return agentrunproto.Result{}, err
				}
			}
		case event.GetResult() != nil:
			var result agentrunproto.Result
			if err := json.Unmarshal(event.GetResult().GetResult(), &result); err != nil {
				return agentrunproto.Result{}, fmt.Errorf("sched: decode agent run result: %w", err)
			}
			if err := result.Validate(run); err != nil {
				return agentrunproto.Result{}, err
			}
			result.Stdout, result.Stderr = stdout, stderr
			return result, nil
		default:
			return agentrunproto.Result{}, errors.New("sched: agent run stream returned an empty event")
		}
	}
}

// RunAgent routes one agent run to its node's vmmd.
func (r *VMMRouter) RunAgent(ctx context.Context, nodeID string, spec AgentRunSpec, run agentrunproto.Request, hooks AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return agentrunproto.Result{}, err
	}
	agentClient, ok := cli.(agentRunVMMClient)
	if !ok {
		return agentrunproto.Result{}, api.NewProblem(501, api.CodeNotImplemented, "Agent runs unavailable", "vmmd client does not support agent runs")
	}
	return agentClient.RunAgent(ctx, spec, run, hooks, cancel)
}

// CaptureAgentSnapshot captures a preset snapshot on nodeID's vmmd.
func (r *VMMRouter) CaptureAgentSnapshot(ctx context.Context, nodeID string, spec AgentRunSpec, namespace, captureID string) (*AgentRunSnapshot, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	agentClient, ok := cli.(agentRunVMMClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented, "Agent runs unavailable", "vmmd client does not support agent runs")
	}
	return agentClient.CaptureAgentSnapshot(ctx, spec, namespace, captureID)
}

func snapshotToProto(s *AgentRunSnapshot) *vmmdpb.AgentRunSnapshot {
	if s == nil {
		return nil
	}
	return &vmmdpb.AgentRunSnapshot{StorageKey: s.StorageKey, VmstateStorageKey: s.VMStateStorageKey, FcVersion: s.FCVersion, MemBytes: s.MemBytes}
}

func relayToProto(r *AgentRunRelay) *vmmdpb.RunAgentRelay {
	if r == nil {
		return nil
	}
	return &vmmdpb.RunAgentRelay{RunId: r.RunID, LeaseToken: r.LeaseToken, TenantId: r.TenantID, AgentId: r.AgentID,
		AgentVersion: int32(r.AgentVersion)}
}

func egressToProto(e *AgentRunEgress) *vmmdpb.RunAgentEgress {
	if e == nil {
		return nil
	}
	return &vmmdpb.RunAgentEgress{Allow: e.Allow, CredentialsSealed: e.CredentialsSealed, CredentialSet: e.CredentialSet}
}

// DeleteSandboxSnapshot removes a warm session snapshot's objects on vmmd
// (DeleteWarmSnapshot, schedd's certificate). A missing object is no error.
func (c *VMMClient) DeleteSandboxSnapshot(ctx context.Context, snap *AgentRunSnapshot) error {
	if c == nil || c.cli == nil {
		return errors.New("sched: nil vmmd sandbox client")
	}
	if snap == nil || snap.StorageKey == "" || snap.VMStateStorageKey == "" {
		return errors.New("sched: a sandbox snapshot without its keys")
	}
	fields, _ := wire.FromContext(ctx)
	if _, err := c.cli.DeleteWarmSnapshot(wire.WithCorrelationOutgoing(ctx, fields), &vmmdpb.DeleteWarmSnapshotRequest{
		StorageKey: snap.StorageKey, VmstateStorageKey: snap.VMStateStorageKey,
	}); err != nil {
		return liftErr(err)
	}
	return nil
}

// CaptureSandboxSnapshot asks vmmd to capture a session's warm snapshot
// (ADR-20261027090013 §12). spec carries no session data or commands.
func (c *VMMClient) CaptureSandboxSnapshot(ctx context.Context, spec SandboxSpec, namespace, captureID string) (*AgentRunSnapshot, error) {
	if c == nil || c.cli == nil {
		return nil, errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.CaptureSandboxSnapshot(wire.WithCorrelationOutgoing(ctx, fields), &vmmdpb.CaptureSandboxSnapshotRequest{
		Instance: spec.Instance, AccountId: spec.AccountID, Plan: string(spec.Plan), BaseKey: spec.BaseKey, LayerKey: spec.LayerKey,
		ImageKey: spec.ImageKey, VcpuCount: int32(spec.VCPU), MemSizeMib: int32(spec.MemSizeMiB), CpuMillicores: int32(spec.CPUMillicores),
		NetworkMode: spec.Network, Namespace: namespace, CaptureId: captureID, Browser: spec.Browser, Docker: spec.Docker,
	})
	if err != nil {
		return nil, liftErr(err)
	}
	snap := resp.GetSnapshot()
	if snap.GetStorageKey() == "" || snap.GetVmstateStorageKey() == "" || snap.GetFcVersion() == "" || snap.GetMemBytes() < 1 {
		return nil, errors.New("sched: vmmd returned an incomplete sandbox snapshot")
	}
	return &AgentRunSnapshot{StorageKey: snap.GetStorageKey(), VMStateStorageKey: snap.GetVmstateStorageKey(),
		FCVersion: snap.GetFcVersion(), MemBytes: snap.GetMemBytes()}, nil
}
