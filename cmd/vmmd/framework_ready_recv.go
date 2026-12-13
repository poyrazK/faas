//go:build linux

// Host-side receiver for framework and lifecycle events. guest-init opens a
// fresh AF_VSOCK STREAM to CID 2, port 1027. Firecracker forwards that stream
// to the sending instance's <vsock.sock>_1027 Unix listener, which JailerVMM
// prepared before boot/restore. The listener supplies the trusted instance id;
// no outer-host AF_VSOCK bind or peer-CID lookup is involved.
//
// The wire shape (mirrored from
// guest/init/{framework_ready,sidecar_events}_proxy_linux.go):
//
//	[1B type=0x01][optional 4B BE uint32 warmup_ms][NUL][runtime]
//	[1B type=0x02][json envelope: sidecar_init_exit]
//	[1B type=0x03][json envelope: sidecar_restart]
//	[1B type=0x04][1B outcome][6B reserved][8B elapsed_ms BE uint64]
//	[1B type=0x05][json envelope: workload_oom]                          ← NEW (Cluster C / ADR-121)
//	[1B type=0x06][json envelope: disk telemetry]
//	[1B type=0x09][json envelope: per-workload qualification config receipt]
//
// The host strips the NUL-terminated runtime and uses the
// preceding 4 bytes (if present) as the warmup_ms duration for
// type=0x01; for type=0x02/0x03 the remainder of the body is a
// small UTF-8 JSON envelope. type=0x04 (issue #667 / ADR-078)
// is the waitUntil(post-response tail) terminal-event channel:
// a 16-byte fixed-size envelope with the per-task outcome
// (completed / failed / timeout) and elapsed_ms in
// milliseconds. type=0x05 (Cluster C / ADR-121) is the
// workload_OOM channel: the guest-init cgroup.events listener
// emits a JSON envelope {peak_mb, plan_mb} when the per-VM
// cgroup v2 leaf detects an oom_kill event. Type outside the
// closed set {0x01 … 0x0C} is dropped with a
// Warn (forward-compatible with future event classes).
//
// Each connection carries one EOF-delimited frame. Lifecycle telemetry is
// capped at 1024 bytes; event publish frames are capped at 64 KiB. Frames are
// parsed and dispatched synchronously inside a bounded listener worker.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appresourceproto"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
)

// VsockFrameworkReadyHostPort mirrors the guest-side
// VsockFrameworkReadyPort. guest-init dials CID 2 on this port and
// Firecracker forwards it to the per-instance Unix listener.
const VsockFrameworkReadyHostPort uint32 = fcvm.VsockGuestEventHostPort

// VsockFrameworkReadyHostTypeReady is the discriminator byte for
// the "ready" message type. Issue #463 / ADR-069 / ADR-071 / PR-C
// adds two more types to the same channel: 0x02 = sidecar_init_exit,
// 0x03 = sidecar_restart. The closed set keeps the wire bounded
// — a future event class picks the next free byte and is its own
// PR.
const (
	VsockFrameworkReadyHostTypeReady    byte = 0x01
	VsockFrameworkReadyHostTypeInitExit byte = 0x02
	VsockFrameworkReadyHostTypeRestart  byte = 0x03
	// VsockFrameworkReadyHostTypeTail (issue #667 / ADR-078)
	// is the discriminator byte for the waitUntil(post-response
	// tail) terminal-event envelope. Same STREAM port 1027
	// channel as framework_ready / sidecar events; the
	// guest-init proxy (guest/init/sidecar_events_proxy_linux.go)
	// emits a 16-byte fixed-size body following the type byte.
	// JailerVMM supplies instance identity from the listener; the
	// elapsed_ms payload feeds the telemetry histogram (PR 5).
	VsockFrameworkReadyHostTypeTail byte = 0x04
	// VsockFrameworkReadyHostTypeWorkloadOOM (Cluster C /
	// ADR-121) is the discriminator byte for the workload-OOM
	// signal emitted by the guest-init cgroup.events listener
	// (guest/init/cgroup_partition_linux.go::WatchOOM). Same
	// STREAM port 1027 channel as the four closed-set siblings;
	// the body is a small UTF-8 JSON envelope
	// {"peak_mb":N,"plan_mb":N}. The host resolves instance
	// identity from the per-instance listener and
	// forwards the (peakMB, planMB) tuple to
	// Manager.ReportWorkloadOOM → schedd
	// Engine.DestroyForWorkloadOOMFailure → whycopy
	// CodeAppRuntimeOOM (templated peak + plan into the
	// customer's ErrorWhy / ErrorFix prose).
	VsockFrameworkReadyHostTypeWorkloadOOM byte = 0x05
	// VsockFrameworkReadyHostTypeDisk carries the latest writable-root
	// filesystem sample emitted by guest-init.
	VsockFrameworkReadyHostTypeDisk byte = 0x06
	// VsockFrameworkReadyHostTypeEventPublish carries a caller-authored
	// event request from the in-guest metadata proxy. The host resolves
	// account identity from the instance-bound listener before persisting it.
	VsockFrameworkReadyHostTypeEventPublish byte = 0x07
	// VsockFrameworkReadyHostTypeSidecarHealth carries a sidecar lifecycle
	// transition from guest-init.
	VsockFrameworkReadyHostTypeSidecarHealth byte = 0x08
	// VsockFrameworkReadyHostTypeQualificationConfig acknowledges that
	// guest-init parsed the private qualification runtime configuration.
	VsockFrameworkReadyHostTypeQualificationConfig byte = 0x09
	// VsockFrameworkReadyHostTypeMemoryPressure carries a guest memory
	// pressure report that schedd turns into an automatic heap capture
	// (ADR-1155). Mirrors guest/init/memory_pressure_linux.go.
	VsockFrameworkReadyHostTypeMemoryPressure byte = 0x0A
	// VsockFrameworkReadyHostTypeEventPublishVerdict carries an in-guest
	// event publish that waits for vmmd's verdict (ADR-20261031102000): a
	// 4-byte big-endian body length, the body, and vmmd's reply. Unlike the
	// other types it is not EOF-delimited.
	VsockFrameworkReadyHostTypeEventPublishVerdict byte = 0x0B
	// VsockFrameworkReadyHostTypeResourceSlot carries ten seconds of the
	// app cgroup's memory and CPU (ADR-20261121170000). Mirrors
	// guest/init/resource_slots_linux.go.
	VsockFrameworkReadyHostTypeResourceSlot byte = 0x0C
)

// memoryPressureWire is the type=0x0A JSON body. Values are MiB. Profiling
// is absent from a guest-init that reported only while profiling, so absent
// means true (ADR-20261102124306).
type memoryPressureWire struct {
	AvailableMB int   `json:"available_mb"`
	TotalMB     int   `json:"total_mb"`
	AnonMB      int   `json:"anon_mb"`
	Profiling   *bool `json:"profiling,omitempty"`
}

// profilingActive reports whether a profile collector was active when the
// guest reported.
func (w memoryPressureWire) profilingActive() bool { return w.Profiling == nil || *w.Profiling }

// vsockMemoryPressureMaxBody bounds the type=0x0A envelope.
const vsockMemoryPressureMaxBody = 256

// Sidecar init-exit status closed enum (issue #463 / ADR-069 /
// PR-C §3, PR-B AC #1). The constants live in
// cmd/vmmd/sidecar_events_emit.go (platform-neutral, no build
// tag) so the same source compiles on darwin + linux. This
// file is //go:build linux; the dispatch consumes the
// constants from the platform-neutral file.

// frameworkReadyMaxDatagram is the upper bound on the STREAM
// body the host will accept. The guest-side wire for type=0x01 is
// at most 5 bytes (1B type + 4B BE uint32 warmup_ms + NUL) plus
// the runtime string (≤ 32 bytes — bounded by the guest runner id
// set {node22, node24, python312, python313, go124}); 64 is a
// comfortable future-proof margin. Type 0x02/0x03 carry a JSON
// envelope that the guest-init proxy caps at
// guest/init::sidecarMaxDatagram = 512 bytes; we read up to
// frameworkReadyMaxDatagram for ALL types so the host bound is
// the larger of the two. 1024 is a generous future-proof margin
// that still pinpoints a runaway sender.
const (
	frameworkReadyMaxDatagram = 1024
	// VsockEventPublishMaxBody is larger than the lifecycle frames but still
	// bounded before the body reaches the event ledger or JSON decoder.
	VsockEventPublishMaxBody uint32 = 64 << 10
)

// FrameworkReadyReceiver parses and dispatches the per-instance streams owned
// by JailerVMM.
//
// emitter (issue #463 / ADR-069 / ADR-071 / PR-C) is the
// audit sink for the sidecar event classes (init_exit /
// restart). Set by WithSidecarEmitter after construction (the
// method lives in sidecar_events_wire.go so cmd/vmmd/main.go
// can call it on every build); nil falls back to a no-op
// emitter so the framework_ready path is unaffected by a
// missing sidecar wiring (e.g. local-dev without a
// state.Store).
type FrameworkReadyReceiver struct {
	ctx                                 context.Context
	log                                 *slog.Logger
	mgr                                 *fcvm.Manager
	emitter                             SidecarEventEmitter
	eventPublisher                      GuestEventPublisher
	eventCapturer                       GuestEventCapturer
	qualificationFrameworkReadyRecorder QualificationFrameworkReadyRecorder
	resourceSlots                       atomic.Pointer[resourceMinutes]
}

// GuestEventPublisher is the host-side persistence seam for the in-guest
// metadata event endpoint. The callback receives the trusted instance id and
// raw JSON request body; callers derive account identity from the instance.
type GuestEventPublisher func(context.Context, string, []byte) error

// GuestEventCapturer records a contained rehearsal guest's event into its run
// (ADR-20261020090000). It receives the instance's installed identity.
type GuestEventCapturer func(ctx context.Context, instance, appID, accountID, runID string, body []byte) error

// StartFrameworkReadyReceiver registers the event channel with JailerVMM.
// JailerVMM binds <vsock.sock>_1027 separately for every instance before
// cold boot or restore. The compute node is itself a nested guest and cannot
// bind CID 2, so a daemon-wide host AF_VSOCK socket is not a valid endpoint.
func StartFrameworkReadyReceiver(ctx context.Context, log *slog.Logger, mgr *fcvm.Manager, jailer *fcvm.JailerVMM) (*FrameworkReadyReceiver, error) {
	if ctx == nil {
		return nil, fmt.Errorf("framework_ready receiver: context is required")
	}
	if jailer == nil {
		return nil, fmt.Errorf("framework_ready receiver: jailer is required")
	}
	if log == nil {
		log = slog.Default()
	}
	r := &FrameworkReadyReceiver{ctx: ctx, log: log, mgr: mgr, emitter: noopSidecarEventEmitter{}}
	if err := jailer.RegisterGuestVsockStreamHandler(VsockFrameworkReadyHostPort, r.handleGuestStream); err != nil {
		return nil, fmt.Errorf("framework_ready receiver register port %d: %w", VsockFrameworkReadyHostPort, err)
	}
	if err := jailer.RegisterEnvironmentQualificationRestoreStreamHandler(VsockFrameworkReadyHostPort, r.handleQualificationRestoreStream); err != nil {
		return nil, fmt.Errorf("qualification framework_ready receiver register port %d: %w", VsockFrameworkReadyHostPort, err)
	}
	log.Info("framework_ready receiver registered", "vsock_host_port", VsockFrameworkReadyHostPort, "transport", "firecracker_uds")
	return r, nil
}

// Close is a no-op. Per-instance listeners are owned by JailerVMM and close
// with the VM; daemon shutdown closes them through the existing Kill path.
func (r *FrameworkReadyReceiver) Close() {}

func (r *FrameworkReadyReceiver) handleGuestStream(instance string, conn net.Conn) (string, error) {
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "read", fmt.Errorf("framework_ready set deadline: %w", err)
	}
	var kind [1]byte
	n, err := io.ReadFull(conn, kind[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return "read", fmt.Errorf("framework_ready read: %w", err)
	}
	if n == 1 && kind[0] == VsockFrameworkReadyHostTypeEventPublishVerdict {
		return r.handleEventPublishVerdict(instance, conn)
	}
	rest, err := io.ReadAll(io.LimitReader(conn, int64(VsockEventPublishMaxBody)+1))
	if err != nil {
		return "read", fmt.Errorf("framework_ready read: %w", err)
	}
	body := append(kind[:n:n], rest...)
	if len(body) > int(VsockEventPublishMaxBody)+1 {
		return "protocol", fmt.Errorf("framework_ready frame %d bytes exceeds event cap %d", len(body), VsockEventPublishMaxBody+1)
	}
	msg, err := parseFrameworkReadyDatagram(body)
	if err != nil {
		return "protocol", fmt.Errorf("framework_ready parse: %w", err)
	}
	if msg.Kind != parseFWReadyKindEventPublish && len(body) > frameworkReadyMaxDatagram {
		return "protocol", fmt.Errorf("framework_ready frame %d bytes exceeds lifecycle cap %d", len(body), frameworkReadyMaxDatagram)
	}
	switch msg.Kind {
	case parseFWReadyKindOK:
		r.dispatchFrameworkReady(instance, msg.WarmupMs)
	case parseFWReadyKindInitExit:
		r.dispatchSidecarInitExit(instance, msg.InitExit)
	case parseFWReadyKindRestart:
		r.dispatchSidecarRestart(instance, msg.Restart)
	case parseFWReadyKindSidecarHealth:
		r.dispatchSidecarHealth(instance, conn, msg.SidecarHealth)
	case parseFWReadyKindTail:
		r.dispatchTailEvent(instance, msg.Tail)
	case parseFWReadyKindWorkloadOOM:
		r.dispatchWorkloadOOM(instance, msg.WorkloadOOM)
	case parseFWReadyKindMemoryPressure:
		if r.mgr != nil {
			p := msg.MemoryPressure
			r.mgr.ReportMemoryPressure(r.ctx, instance, p.AvailableMB, p.TotalMB, p.AnonMB, p.profilingActive())
		}
	case parseFWReadyKindDisk:
		r.dispatchDiskUsage(instance, msg.Disk)
	case parseFWReadyKindResourceSlot:
		if slots := r.resourceSlots.Load(); slots != nil {
			slots.observe(instance, msg.ResourceSlot, time.Now())
		}
	case parseFWReadyKindLiveAppResources:
		if r.mgr != nil {
			w := msg.LiveAppResources
			var peak int
			if w.CPUPeakMillicores != nil {
				peak = *w.CPUPeakMillicores
			}
			r.mgr.ReportAppResources(instance, w.MemoryMB, w.MemoryLimitMB, peak, w.CPUPeakMillicores != nil, time.Now())
		}
	case parseFWReadyKindEventPublish:
		r.dispatchEventPublish(instance, msg.EventPublish)
	case parseFWReadyKindQualificationConfig:
		if r.mgr == nil {
			r.log.Warn("qualification config receipt has no manager", "instance", instance)
			return "protocol", fmt.Errorf("qualification config receipt manager is unavailable")
		}
		if err := r.mgr.MarkEnvironmentQualificationConfigApplied(instance, msg.QualificationConfig); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				// A receipt arriving after its qualification waiter was
				// canceled or timed out is stale. It must not poison the
				// shared VM event receiver's health.
				return "", nil
			}
			r.log.Debug("qualification config receipt rejected", "instance", instance, "err", err)
			return "protocol", err
		}
	}
	return "", nil
}

// handleQualificationRestoreStream accepts the guest configuration receipt
// and its framework-ready event. Other serving, sidecar, OOM, and customer
// event types remain unavailable to a qualification restore.
func (r *FrameworkReadyReceiver) handleQualificationRestoreStream(ctx context.Context, execution state.EnvironmentQualificationExecution, conn net.Conn) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	body, err := io.ReadAll(io.LimitReader(conn, int64(frameworkReadyMaxDatagram)+2))
	if err != nil {
		return fmt.Errorf("qualification framework_ready read: %w", err)
	}
	if len(body) > frameworkReadyMaxDatagram {
		return fmt.Errorf("qualification framework_ready frame exceeds %d bytes", frameworkReadyMaxDatagram)
	}
	msg, err := parseFrameworkReadyDatagram(body)
	if err != nil {
		return fmt.Errorf("qualification framework_ready parse: %w", err)
	}
	switch msg.Kind {
	case parseFWReadyKindQualificationConfig:
		if r.mgr == nil {
			return errors.New("qualification config receipt manager is unavailable")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.mgr.MarkEnvironmentQualificationConfigApplied(execution.InstanceID, msg.QualificationConfig)
	case parseFWReadyKindOK:
		if msg.Runtime == "" || r.qualificationFrameworkReadyRecorder == nil {
			return errors.New("qualification framework-ready receipt recorder is unavailable")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return r.qualificationFrameworkReadyRecorder(ctx, execution, msg.Runtime, msg.WarmupMs)
	default:
		return fmt.Errorf("qualification framework_ready rejected event kind %s", msg.TypeLabel())
	}
}

// dispatchFrameworkReady (extracted from the loop body, issue
// #463 / ADR-069 / ADR-071 / PR-C): the type=0x01 dispatch path.
// Stamps the per-instance `framework_ready_at` clock and
// observes the warmup histogram. The receiver's stored ctx is
// passed so a cmd shutdown cancels the call before it returns
// to the loop. Runtime label is the runner id from the wire
// (e.g. "node22"). The Manager's histogram already stamped under
// (runtime, appID).
func (r *FrameworkReadyReceiver) dispatchFrameworkReady(instance string, warmupMs int64) {
	stamped, appID, runtime, merr := r.mgr.MarkInstanceFrameworkReady(r.ctx, instance, warmupMs)
	if merr != nil {
		r.log.Warn("framework_ready manager call", "err", merr)
		return
	}
	if !stamped {
		r.log.Debug("framework_ready manager found no live instance",
			"instance", instance)
		return
	}
	_ = appID
	_ = runtime
}

// dispatchSidecarInitExit (issue #463 / ADR-069 / ADR-071 /
// PR-C §3): the type=0x02 dispatch path. Resolves the
// (instance → appID, deploymentID) join via Manager and
// forwards the wire envelope to the sidecar-event emitter.
// A failed lookup (the instance parked between the guest's
// send and our recv) is logged at Debug, not Warn — the
// audit is best-effort.
//
// PR-B AC #1: deploymentID is resolved via the new
// InstanceDeploymentIDAndAppID helper (single lock-held
// read so a Park racing the STREAM recv returns a consistent
// pair). Empty deploymentID (legacy pre-PR-B wake) is
// tolerated — the emitter skips the deploy-row flip on "",
// but the audit row still lands.
func (r *FrameworkReadyReceiver) dispatchSidecarInitExit(instance string, wire sidecarInitExitWire) {
	if wire.Status != sidecarStatusInitOK && wire.Status != sidecarStatusInitFailed {
		r.log.Warn("sidecar_init_exit unknown status", "instance", instance, "status", wire.Status)
		return
	}
	depID, appID, perr := r.mgr.InstanceSidecarOwner(instance, wire.Sidecar)
	if perr != nil {
		r.log.Debug("sidecar_init_exit dropped", "instance", instance, "err", perr)
		return
	}
	r.emitter.EmitSidecarInitExit(r.ctx, instance, appID, depID, "" /* wakeID not on wire — see pkg/events.SidecarInitExit's struct doc */, wire)
	if wire.Status == sidecarStatusInitFailed {
		// AC #1 surface: a failed init is a hard fail, and
		// the operator-visible audit must show
		// failure_class: user_error. The audit row is keyed
		// on (deployment_id, sidecar) so the deployments UI
		// can group init-side failures across the fleet.
		r.log.Error("sidecar_init_exit init_failed (AC #1)",
			"instance", instance, "app_id", appID, "deployment_id", depID,
			"sidecar", wire.Sidecar,
			"exit_code", wire.ExitCode, "duration_ms", wire.DurationMs)
	}
}

// dispatchSidecarRestart (issue #463 / ADR-069 / ADR-071 /
// PR-C §4): the type=0x03 dispatch path. Same join as init_exit;
// PR-C §4 increments the vmmd_sidecar_restart_total counter
// in the emitter (the counter lives on wire.OpsMetrics which the
// emitter wraps). Wired here so the §3 commit ships both
// dispatch arms; the §4 commit only needs to add the
// guest-init Supervisor.OnCrash emit hook to actually drive
// type=0x03.
func (r *FrameworkReadyReceiver) dispatchSidecarRestart(instance string, wire sidecarRestartWire) {
	_, appID, perr := r.mgr.InstanceSidecarOwner(instance, wire.Sidecar)
	if perr != nil {
		r.log.Debug("sidecar_restart dropped", "instance", instance, "err", perr)
		return
	}
	r.emitter.EmitSidecarRestart(r.ctx, instance, appID, "" /* wakeID not on wire — see pkg/events.SidecarRestart's struct doc */, wire)
}

// dispatchSidecarHealth translates the type=0x08 lifecycle signal into the
// platform emitter. The closed status set keeps the event stream bounded and
// makes dashboards safe to group by status.
func (r *FrameworkReadyReceiver) dispatchSidecarHealth(instance string, conn net.Conn, wire sidecarHealthWire) {
	switch wire.Status {
	case sidecarHealthStarting, sidecarHealthHealthy, sidecarHealthUnhealthy,
		sidecarHealthRestarting, sidecarHealthFailed, sidecarHealthReady,
		sidecarHealthUnready:
	default:
		r.log.Warn("sidecar_health unknown status", "instance", instance, "status", wire.Status)
		return
	}
	wire.Reason = clampSidecarHealthReason(wire.Reason)
	appID, wakeID, nodeID, perr := r.mgr.InstanceTrafficIdentity(instance)
	if perr == nil {
		// Only a sidecar the instance declared may report health.
		_, _, perr = r.mgr.InstanceSidecarOwner(instance, wire.Sidecar)
	}
	if perr != nil {
		r.log.Debug("sidecar_health dropped", "instance", instance, "err", perr)
		return
	}
	origin, identified := fcvm.GuestVsockOrigin(conn)
	if !identified || origin.AppID != appID || origin.WakeID != wakeID || origin.NodeID != nodeID {
		r.log.Debug("sidecar_health retired or unidentified VM stream", "instance", instance)
		return
	}
	r.emitter.EmitSidecarHealth(r.ctx, instance, origin.AppID, origin.WakeID, origin.NodeID, wire)
}

func clampSidecarHealthReason(reason string) string {
	if len(reason) <= 256 {
		return reason
	}
	runes := []rune(reason)
	if len(runes) > 256 {
		runes = runes[:256]
	}
	for len(runes) > 0 && len(string(runes)) > 256 {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

// dispatchTailEvent (issue #667 / ADR-078): the type=0x04
// dispatch path. Decrements the in-memory TailCount via the
// Manager's MarkInstanceTailTerminal + mirrors the decrement to
// the SQL `tail_count` column (via the Manager's optional
// TailTerminalStamper). The elapsed_ms payload is currently
// read-but-not-acted-on — PR 5 wires the
// guest_tail_seconds histogram to observe it. A closed-set
// outcome guard surfaces unknown bytes at Warn (a runner
// emitting an unknown outcome is a wire-incompatible bug).
func (r *FrameworkReadyReceiver) dispatchTailEvent(instance string, wire parseFWReadyTailWire) {
	// Closed-set guard. An unknown outcome byte means the
	// guest-init proxy shipped a wire-incompatible value —
	// the closed-set constant in
	// guest/init/sidecar_events_proxy_linux.go is the
	// source of truth; if a new outcome is added there,
	// the union here and the byte set in pkg/fcvm must
	// move together.
	var outcome fcvm.TailOutcome
	switch wire.Outcome {
	case tailEventOutcomeCompleted:
		outcome = fcvm.TailOutcomeCompleted
	case tailEventOutcomeFailed:
		outcome = fcvm.TailOutcomeFailed
	case tailEventOutcomeTimeout:
		outcome = fcvm.TailOutcomeTimeout
	default:
		r.log.Warn("tail_event unknown outcome",
			"instance", instance, "outcome", wire.Outcome)
		return
	}
	stamped, appID, merr := r.mgr.MarkInstanceTailTerminal(r.ctx, instance, outcome, wire.ElapsedMs)
	if merr != nil {
		r.log.Warn("tail_event manager call", "err", merr)
		return
	}
	if !stamped {
		r.log.Debug("tail_event manager found no live instance",
			"instance", instance)
		return
	}
	_ = appID
}

// dispatchWorkloadOOM (Cluster C / ADR-121) is the type=0x05
// dispatch path. The guest-init cgroup.events listener
// detected an oom_kill on the per-VM workload cgroup v2 leaf
// and emitted the (peakMB, planMB) tuple over STREAM. The host
// forwards the tuple to the Manager's optional workload-OOM
// sink (wired in cmd/vmmd/main.go via fcvm.WithWorkloadOOMSink),
// which in turn relays it to the schedd via the
// ReportWorkloadOOM gRPC. The schedd stamps the deployment
// with CodeAppRuntimeOOM and the whycopy Observed prose
// (peak_mb + plan_mb templated into Why / Fix).
//
// Best-effort delivery: the guest-init exits its listener
// after one emit (the workload is dead, the VM is about to be
// torn down); a relay failure is logged at Warn, not Fatal,
// because the customer's deploy was going to fail anyway.
// The Manager's ReportWorkloadOOM is nil-safe: if the sink
// was not wired (e.g. local-dev vmmd without schedd), the
// call is a no-op.
func (r *FrameworkReadyReceiver) dispatchWorkloadOOM(instance string, wire workloadOOMWire) {
	if r.mgr == nil {
		return
	}
	// peak_mb + plan_mb flow verbatim into the schedd; the
	// whycopy Observed closure signs struct{ PeakMB, PlanMB int }
	// (pkg/whycopy/whycopy.go::CodeAppRuntimeOOM). Zero values
	// are tolerated at this boundary — the engine stamps
	// whatever it gets; templating with peak=0 just degrades
	// the customer's ErrorWhy to a generic prose (still stamps
	// the code, doesn't fail the flow).
	r.mgr.ReportWorkloadOOM(r.ctx, instance, wire.PeakMB, wire.PlanMB)
	r.log.Debug("workload_oom dispatched", "instance", instance,
		"peak_mb", wire.PeakMB, "plan_mb", wire.PlanMB)
}

func (r *FrameworkReadyReceiver) dispatchDiskUsage(instance string, wire diskUsageWire) {
	if r.mgr == nil {
		return
	}
	pressure, changed := r.mgr.ReportDiskUsage(instance, wire.UsedBytes, wire.CapacityBytes)
	if !changed {
		return
	}
	if pressure == fcvm.DiskPressureNormal {
		r.log.Info("guest writable filesystem pressure recovered", "instance", instance, "pressure", pressure.String())
		return
	}
	r.log.Warn("guest writable filesystem pressure", "instance", instance,
		"pressure", pressure.String(), "used_bytes", wire.UsedBytes,
		"capacity_bytes", wire.CapacityBytes)
}

// dispatchEventPublish handles a type=0x07 publish from a guest-init that
// does not wait for an answer. A refusal can only be logged.
func (r *FrameworkReadyReceiver) dispatchEventPublish(instance string, payload []byte) {
	_ = r.publishGuestEvent(r.ctx, instance, payload)
}

// publishGuestEvent persists one in-guest publish and reports why it was
// refused, if it was. Every refusal is logged, as before verdicts existed.
func (r *FrameworkReadyReceiver) publishGuestEvent(ctx context.Context, instance string, payload []byte) error {
	// A contained rehearsal guest's events are captured into its run and never
	// reach the account's event bus (ADR-20261020090000).
	if r.mgr != nil {
		if app, account, run, contained := r.mgr.InstanceRehearsalEventIdentity(instance); contained {
			if r.eventCapturer == nil {
				r.log.Warn("rehearsal event capture unavailable", "instance", instance)
				return errGuestEventPublishUnavailable
			}
			if err := r.eventCapturer(ctx, instance, app, account, run, payload); err != nil {
				r.log.Warn("rehearsal event capture failed", "instance", instance, "err", err)
				return err
			}
			return nil
		}
	}
	if r.eventPublisher == nil || r.mgr == nil {
		r.log.Warn("event publish receiver unavailable", "instance", instance)
		return errGuestEventPublishUnavailable
	}
	if _, _, err := r.mgr.InstanceExternalActionIdentity(ctx, instance); err != nil {
		r.log.Warn("event publish identity unavailable", "instance", instance, "err", err)
		return err
	}
	if err := r.eventPublisher(ctx, instance, payload); err != nil {
		r.log.Warn("in-guest event publish failed", "instance", instance, "err", err)
		return err
	}
	return nil
}

// handleEventPublishVerdict serves a type=0x0B publish (ADR-20261031102000):
// a 4-byte big-endian body length and the body, answered with a 2-byte
// big-endian length and vmmd's JSON verdict. guest-init returns the verdict
// to the app, so a refused event is no longer acknowledged with 202. Neither
// side waits for EOF: Firecracker's vsock does not reliably carry a
// half-close.
func (r *FrameworkReadyReceiver) handleEventPublishVerdict(instance string, conn net.Conn) (string, error) {
	var size [4]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return "read", fmt.Errorf("event publish verdict length: %w", err)
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > uint32(VsockEventPublishMaxBody) {
		return "protocol", fmt.Errorf("event publish verdict body %d bytes outside 1..%d", n, VsockEventPublishMaxBody)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(conn, body); err != nil {
		return "read", fmt.Errorf("event publish verdict body: %w", err)
	}
	ctx, cancel := context.WithTimeout(r.ctx, guestEventPublishBudget)
	verdict := guestEventPublishVerdict(r.publishGuestEvent(ctx, instance, body))
	cancel()
	reply, err := json.Marshal(verdict)
	if err != nil {
		return "protocol", fmt.Errorf("event publish verdict encode: %w", err)
	}
	if len(reply) > api.EventPublishVerdictMaxBytes {
		return "protocol", fmt.Errorf("event publish verdict %d bytes exceeds %d", len(reply), api.EventPublishVerdictMaxBytes)
	}
	frame := make([]byte, 2+len(reply))
	binary.BigEndian.PutUint16(frame, uint16(len(reply)))
	copy(frame[2:], reply)
	if err := conn.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return "write", fmt.Errorf("event publish verdict deadline: %w", err)
	}
	if _, err := conn.Write(frame); err != nil {
		return "write", fmt.Errorf("event publish verdict write: %w", err)
	}
	return "", nil
}

// parseFWKind is the discriminator for
// parseFrameworkReadyDatagram (issue #463 / ADR-069 /
// ADR-071 / PR-C, extended for tail events in issue #667 /
// ADR-078, extended for workload OOM in Cluster C /
// ADR-121). Closed set: OK for type=0x01, InitExit for
// type=0x02, Restart for type=0x03, Tail for type=0x04,
// WorkloadOOM for type=0x05, DiskTelemetry for type=0x06,
// EventPublish for type=0x07, SidecarHealth for type=0x08, and the private
// qualification config receipt for type=0x09.
type parseFWKind uint8

const (
	parseFWReadyKindUnknown parseFWKind = iota
	parseFWReadyKindOK
	parseFWReadyKindInitExit
	parseFWReadyKindRestart
	// parseFWReadyKindTail (issue #667 / ADR-078) — the
	// waitUntil terminal-event receipt (type=0x04).
	parseFWReadyKindTail
	// parseFWReadyKindWorkloadOOM (Cluster C / ADR-121) — the
	// workload OOM receipt (type=0x05) carrying a small
	// UTF-8 JSON envelope with peak_mb / plan_mb.
	parseFWReadyKindWorkloadOOM
	// parseFWReadyKindDisk carries guest writable-root filesystem usage.
	parseFWReadyKindDisk
	// parseFWReadyKindEventPublish carries the raw JSON request from the
	// in-guest metadata event endpoint.
	parseFWReadyKindEventPublish
	// parseFWReadyKindSidecarHealth carries bounded guest-init sidecar
	// lifecycle transitions (type=0x08).
	parseFWReadyKindSidecarHealth
	parseFWReadyKindQualificationConfig
	parseFWReadyKindMemoryPressure
	parseFWReadyKindResourceSlot
	parseFWReadyKindLiveAppResources
)

// tailEventOutcome (issue #667 / ADR-078) mirrors the
// guest-init wire byte for the per-task outcome. Duplicated
// from pkg/fcvm.TailOutcomeClosed set because cmd/vmmd does
// not import pkg/fcvm (cmd/vmmd IS the consumer; it imports
// the Manager but the Manager only exposes the typed
// TailOutcome from the package boundary — keeping the byte
// value here too is the wire-correctness guard the
// parseFWReadyMsg.Tail decoder relies on).
const (
	tailEventOutcomeCompleted byte = 0x01
	tailEventOutcomeFailed    byte = 0x02
	tailEventOutcomeTimeout   byte = 0x03
)

// parseFWReadyMsg is the typed return of
// parseFrameworkReadyDatagram. Type=0x01 fills WarmupMs +
// Kind; type=0x02/0x03 fill the matching envelope; type=0x04
// fills the Tail outcome + elapsed_ms; type=0x05 (Cluster C /
// ADR-121) fills WorkloadOOM's peak_mb + plan_mb; type=0x06 fills Disk's
// used_bytes + capacity_bytes; type=0x07 fills EventPublish's raw JSON
// body. The
// instance id is NOT on the wire — the host resolves it from
// the STREAM peer CID.
type parseFWReadyMsg struct {
	Kind     parseFWKind
	WarmupMs int64
	// runtime carries the runner id (e.g. "node22") for type=0x01 only.
	Runtime       string
	InitExit      sidecarInitExitWire
	Restart       sidecarRestartWire
	SidecarHealth sidecarHealthWire
	// Tail (issue #667 / ADR-078) carries the per-task
	// outcome + elapsed_ms for type=0x04 only. Outcome is the
	// closed enum byte (1=completed, 2=failed, 3=timeout);
	// ElapsedMs is the wall-clock duration from waitUntil
	// registration to terminal in milliseconds.
	Tail parseFWReadyTailWire
	// WorkloadOOM (Cluster C / ADR-121) carries the peak /
	// plan MB tuple for type=0x05 only. Both are wall-clock
	// integers MB units; the host flows them verbatim into
	// Manager.ReportWorkloadOOM → schedd
	// Engine.DestroyForWorkloadOOMFailure → whycopy
	// CodeAppRuntimeOOM Observed closure template. Zero
	// values are tolerated at the wire (the engine guard
	// is downstream).
	WorkloadOOM         workloadOOMWire
	Disk                diskUsageWire
	EventPublish        []byte
	QualificationConfig fcvm.EnvironmentQualificationConfigReceipt
	MemoryPressure      memoryPressureWire
	ResourceSlot        resourceSlotWire
	LiveAppResources    appresourceproto.Sample
}

type diskUsageWire struct {
	UsedBytes     int64 `json:"used_bytes"`
	CapacityBytes int64 `json:"capacity_bytes"`
}

// parseFWReadyTailWire is the type=0x04 body view (issue #667 /
// ADR-078). The wire is fixed-size: [1B type][1B outcome][6B
// reserved][8B BE uint64 elapsed_ms]; the type byte is
// stripped by parseFrameworkReadyDatagram before this struct
// is populated.
type parseFWReadyTailWire struct {
	Outcome   byte
	ElapsedMs int64
}

// workloadOOMWire is the type=0x05 body view (Cluster C /
// ADR-121). The wire is a small UTF-8 JSON envelope following
// the type byte; shape:
//
//	[1B type=0x05][json:{"peak_mb":N,"plan_mb":N}]
//
// Body cap: see VsockWorkloadOOMMaxBody (256 bytes — the JSON
// envelope of two ints is < 32 bytes; 256 is a generous
// future-proof margin). The same struct is mirrored on the
// guest-init emit side at guest/init/framework_ready_emit.go
// (the values flow end-to-end into the schedd's
// whycopy.Observed closure). The host does NOT validate the
// numeric ranges here — payload hygiene is the guest's
// responsibility; the schedd engine stamps whatever it
// receives (the typed int conversion at
// SchedAPI.DestroyForWorkloadOOMFailure is the schema
// boundary).
type workloadOOMWire struct {
	PeakMB int `json:"peak_mb"`
	PlanMB int `json:"plan_mb"`
}

// VsockWorkloadOOMMaxBody is the upper bound the host
// will read for the type=0x05 JSON envelope. The actual
// payload is < 32 bytes; the 256-byte bound is a
// future-proof margin that still pinpoints a runaway sender.
const VsockWorkloadOOMMaxBody uint32 = 256

// TypeLabel returns a human-readable label of the discriminated
// type, used only for diagnostic logs (Debug level).
func (m parseFWReadyMsg) TypeLabel() string {
	switch m.Kind {
	case parseFWReadyKindOK:
		return fmt.Sprintf("framework_ready(0x%02x)", VsockFrameworkReadyHostTypeReady)
	case parseFWReadyKindInitExit:
		return fmt.Sprintf("sidecar_init_exit(0x%02x)", VsockFrameworkReadyHostTypeInitExit)
	case parseFWReadyKindRestart:
		return fmt.Sprintf("sidecar_restart(0x%02x)", VsockFrameworkReadyHostTypeRestart)
	case parseFWReadyKindTail:
		return fmt.Sprintf("tail_event(0x%02x)", VsockFrameworkReadyHostTypeTail)
	case parseFWReadyKindWorkloadOOM:
		return fmt.Sprintf("workload_oom(0x%02x)", VsockFrameworkReadyHostTypeWorkloadOOM)
	case parseFWReadyKindDisk:
		return fmt.Sprintf("disk_telemetry(0x%02x)", VsockFrameworkReadyHostTypeDisk)
	case parseFWReadyKindEventPublish:
		return fmt.Sprintf("event_publish(0x%02x)", VsockFrameworkReadyHostTypeEventPublish)
	case parseFWReadyKindSidecarHealth:
		return fmt.Sprintf("sidecar_health(0x%02x)", VsockFrameworkReadyHostTypeSidecarHealth)
	case parseFWReadyKindQualificationConfig:
		return fmt.Sprintf("qualification_config(0x%02x)", VsockFrameworkReadyHostTypeQualificationConfig)
	case parseFWReadyKindMemoryPressure:
		return fmt.Sprintf("memory_pressure(0x%02x)", VsockFrameworkReadyHostTypeMemoryPressure)
	case parseFWReadyKindResourceSlot:
		return fmt.Sprintf("resource_slot(0x%02x)", VsockFrameworkReadyHostTypeResourceSlot)
	case parseFWReadyKindLiveAppResources:
		return fmt.Sprintf("live_app_resources(0x%02x)", appresourceproto.EventType)
	default:
		return "unknown"
	}
}

// parseFrameworkReadyDatagram parses one STREAM body into the
// typed parseFWReadyMsg union. Closed type set: 0x01
// (framework_ready), 0x02 (sidecar_init_exit), 0x03
// (sidecar_restart), 0x04 (tail_event, issue #667 / ADR-078).
// The instance id is NOT on the wire — the host resolves it
// from the STREAM peer CID instead.
func parseFrameworkReadyDatagram(b []byte) (parseFWReadyMsg, error) {
	var msg parseFWReadyMsg
	if len(b) == 0 {
		return msg, fmt.Errorf("empty body")
	}
	rest := b[1:]
	switch b[0] {
	case VsockFrameworkReadyHostTypeReady:
		msg.Kind = parseFWReadyKindOK
		var warmup int64
		if len(rest) >= 4 {
			warmup = int64(binary.BigEndian.Uint32(rest[:4]))
			rest = rest[4:]
		}
		// rest is now [NUL][runtime string]. The NUL is
		// the boundary marker the proxy inserted; the
		// runtime tail follows.
		if idx := indexNUL(rest); idx >= 0 {
			msg.Runtime = string(rest[idx+1:])
		}
		msg.WarmupMs = warmup
	case VsockFrameworkReadyHostTypeInitExit:
		msg.Kind = parseFWReadyKindInitExit
		// The body after the type byte is a UTF-8 JSON
		// envelope. json.Unmarshal tolerates trailing
		// whitespace; it does NOT tolerate trailing bytes
		// past the JSON value, so the guest proxy's
		// canonical shape (a single JSON object, no
		// trailing junk) is what we rely on.
		if err := json.Unmarshal(rest, &msg.InitExit); err != nil {
			return msg, fmt.Errorf("sidecar_init_exit: %w", err)
		}
	case VsockFrameworkReadyHostTypeRestart:
		msg.Kind = parseFWReadyKindRestart
		if err := json.Unmarshal(rest, &msg.Restart); err != nil {
			return msg, fmt.Errorf("sidecar_restart: %w", err)
		}
	case VsockFrameworkReadyHostTypeSidecarHealth:
		if len(rest) > 512 {
			return msg, fmt.Errorf("sidecar_health: body too large: %d", len(rest))
		}
		msg.Kind = parseFWReadyKindSidecarHealth
		if err := json.Unmarshal(rest, &msg.SidecarHealth); err != nil {
			return msg, fmt.Errorf("sidecar_health: %w", err)
		}
	case VsockFrameworkReadyHostTypeTail:
		// Issue #667 / ADR-078: waitUntil terminal-event
		// envelope. Wire layout after the type byte is
		// fixed-size:
		//   [1B outcome][6B reserved][8B BE uint64 elapsed_ms]
		// Total: 15 bytes of payload. The reserved 6 bytes
		// stay 0x00 in PR 3 — reserved for a future
		// wire-level instance_id (the host currently
		// resolves instance identity via the STREAM peer CID).
		// Short-read tolerance: any missing trailing bytes
		// surface as 0 (the runner-side emit guarantees the
		// full 15 bytes — a short read means the kernel
		// truncated the STREAM, which is logged at Debug and
		// dropped via the loop's existing per-STREAM error
		// handling).
		msg.Kind = parseFWReadyKindTail
		if len(rest) < 1 {
			return msg, fmt.Errorf("tail_event: missing outcome byte")
		}
		msg.Tail.Outcome = rest[0]
		// rest[1:7] reserved — intentionally not read; we
		// don't widen the struct to a slice of 6 bytes
		// just to discard it.
		if len(rest) >= 15 {
			msg.Tail.ElapsedMs = int64(binary.BigEndian.Uint64(rest[7:15]))
		}
	case VsockFrameworkReadyHostTypeMemoryPressure:
		if uint32(len(rest)) > vsockMemoryPressureMaxBody {
			return msg, fmt.Errorf("memory_pressure: body too large: %d", len(rest))
		}
		msg.Kind = parseFWReadyKindMemoryPressure
		if err := json.Unmarshal(rest, &msg.MemoryPressure); err != nil {
			return msg, fmt.Errorf("memory_pressure: %w", err)
		}
	case VsockFrameworkReadyHostTypeResourceSlot:
		if len(rest) > api.RouteResourceGuestFrameMaxBytes {
			return msg, fmt.Errorf("resource_slot: body too large: %d", len(rest))
		}
		if err := json.Unmarshal(rest, &msg.ResourceSlot); err != nil {
			return msg, fmt.Errorf("resource_slot: %w", err)
		}
		if !msg.ResourceSlot.valid() {
			return msg, fmt.Errorf("resource_slot: invalid sample")
		}
		msg.Kind = parseFWReadyKindResourceSlot
	case appresourceproto.EventType:
		live, err := appresourceproto.Decode(rest)
		if err != nil {
			return msg, err
		}
		msg.Kind = parseFWReadyKindLiveAppResources
		msg.LiveAppResources = live
	case VsockFrameworkReadyHostTypeWorkloadOOM:
		// Cluster C / ADR-121: workload OOM signal emitted
		// by the guest-init cgroup.events listener
		// (guest/init/cgroup_partition_linux.go::WatchOOM).
		// Wire layout after the type byte is a small
		// UTF-8 JSON envelope:
		//   {"peak_mb":<int>,"plan_mb":<int>}
		// A malformed JSON envelope is rejected here
		// (the dispatcher never sees it). The numeric
		// ranges (peak_mb > 0, plan_mb > 0, peak_mb
		// ≤ plan_mb) are intentionally NOT enforced at the
		// host — payload hygiene is the guest's
		// responsibility; the schedd engine is the type
		// boundary and stamps whatever it receives.
		//
		// Review finding #5: the body cap is now enforced
		// here. The read buffer is frameworkReadyMaxDatagram
		// = 1024 (a generous margin that bounds ALL types),
		// but the workload-OOM envelope is ≤ 32 bytes; a
		// guest emitting > VsockWorkloadOOMMaxBody is a
		// bug (the guest-side EmitWorkloadOOM clamps to
		// workloadOOMEmitMaxBody = 256 before the socket
		// opens). The host-side cap catches a hostile or
		// buggy guest that bypasses the guest-side clamp.
		if uint32(len(rest)) > VsockWorkloadOOMMaxBody {
			return msg, fmt.Errorf("workload_oom: body too large: %d > %d",
				len(rest), VsockWorkloadOOMMaxBody)
		}
		msg.Kind = parseFWReadyKindWorkloadOOM
		if err := json.Unmarshal(rest, &msg.WorkloadOOM); err != nil {
			return msg, fmt.Errorf("workload_oom: %w", err)
		}
	case VsockFrameworkReadyHostTypeDisk:
		if uint32(len(rest)) > 256 {
			return msg, fmt.Errorf("disk_telemetry: body too large: %d", len(rest))
		}
		if err := json.Unmarshal(rest, &msg.Disk); err != nil {
			return msg, fmt.Errorf("disk_telemetry: %w", err)
		}
		if msg.Disk.UsedBytes < 0 || msg.Disk.CapacityBytes <= 0 || msg.Disk.UsedBytes > msg.Disk.CapacityBytes {
			return msg, fmt.Errorf("disk_telemetry: invalid sample used=%d capacity=%d", msg.Disk.UsedBytes, msg.Disk.CapacityBytes)
		}
		msg.Kind = parseFWReadyKindDisk
	case VsockFrameworkReadyHostTypeEventPublish:
		if len(rest) == 0 || uint32(len(rest)) > VsockEventPublishMaxBody || !json.Valid(rest) {
			return msg, fmt.Errorf("event_publish: invalid JSON body")
		}
		msg.Kind = parseFWReadyKindEventPublish
		msg.EventPublish = append([]byte(nil), rest...)
	case VsockFrameworkReadyHostTypeQualificationConfig:
		if len(rest) > frameworkReadyMaxDatagram-1 {
			return msg, fmt.Errorf("qualification_config: body too large: %d", len(rest))
		}
		if err := json.Unmarshal(rest, &msg.QualificationConfig); err != nil {
			return msg, fmt.Errorf("qualification_config: %w", err)
		}
		receipt := msg.QualificationConfig
		if len(receipt.Token) != 36 || !validQualificationReceiptWorkloadName(receipt.Workload) {
			return msg, fmt.Errorf("qualification_config: invalid receipt fields")
		}
		if receipt.Workload == fcvm.WorkloadNameMain {
			if !validSHA256Hex(receipt.APIEnvSHA256) || !validSHA256Hex(receipt.SecretKeysMAC) || receipt.ConfigMAC != "" {
				return msg, fmt.Errorf("qualification_config: invalid main receipt fields")
			}
		} else if receipt.APIEnvSHA256 != "" || receipt.SecretsFileRead || receipt.SecretKeysMAC != "" || !validSHA256Hex(receipt.ConfigMAC) {
			return msg, fmt.Errorf("qualification_config: invalid sidecar receipt fields")
		}
		msg.Kind = parseFWReadyKindQualificationConfig
	default:
		return msg, fmt.Errorf("unknown msg sub-type 0x%02x", b[0])
	}
	return msg, nil
}

func validQualificationReceiptWorkloadName(name string) bool {
	if name == fcvm.WorkloadNameMain {
		return true
	}
	if name == "" || len(name) > 63 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' || i == 0 && c == '-' {
			return false
		}
	}
	return true
}

func validSHA256Hex(value string) bool {
	if len(value) != hex.EncodedLen(sha256.Size) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func indexNUL(b []byte) int {
	for i, c := range b {
		if c == 0 {
			return i
		}
	}
	return -1
}
