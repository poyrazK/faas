package scheddgrpc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/grpcerr"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/storagekey"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// AgentRunRunner is the sched.AgentRunner surface RunAgent uses.
type AgentRunRunner interface {
	Run(ctx context.Context, a sched.AgentRunAdmission, run agentrunproto.Request, placed func(sched.AgentRunPlacement) error, hooks sched.AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error)
}

// WithAgentRunner serves RunAgent (ADR-20261027090010 §6). Without it, or with a nil
// runner, RunAgent answers Unimplemented.
func (s *Server) WithAgentRunner(runner AgentRunRunner) *Server {
	s.agentRuns = runner
	return s
}

// RunAgent admits one agent run on the agent pool and streams it. A placed
// run boots only after agentd's proceed frame; an error before proceed means
// nothing booted, so agentd may queue the run again. A stream that starts
// with attach takes over a run another agentd handed over.
func (s *Server) RunAgent(stream scheddpb.Schedd_RunAgentServer) error {
	const op = "RunAgent"
	started := time.Now()
	var opErr error
	defer func() { s.ops.Observe(op, time.Since(started), opErr) }()
	if s.agentRuns == nil {
		opErr = status.Error(codes.Unimplemented, "schedd agent runs are not enabled")
		return opErr
	}
	first, err := stream.Recv()
	if err != nil {
		opErr = err
		return err
	}
	if attach := first.GetAttach(); attach != nil {
		opErr = s.attachAgentRun(stream, attach)
		return opErr
	}
	admission, run, err := agentRunStartFromProto(first.GetStart())
	if err != nil {
		opErr = err
		return err
	}
	var leaseToken string
	if admission.Relay != nil {
		leaseToken = admission.Relay.LeaseToken
	}
	session, out := newAgentRunSession(stream, admission.RunID, leaseToken)
	go session.watch(out, &s.heldRuns)
	go func() {
		defer close(session.done)
		session.result, session.err = s.agentRuns.Run(session.ctx, admission, run, session.placed, session.hooks(), session.cancel)
	}()
	opErr = session.serve(out)
	return opErr
}

// attachAgentRun continues a run handed over to this schedd on a new stream.
func (s *Server) attachAgentRun(stream scheddpb.Schedd_RunAgentServer, attach *scheddpb.AgentRunAttach) error {
	session := s.heldRuns.take(attach.GetRunId(), attach.GetLeaseToken())
	if session == nil {
		return status.Error(codes.NotFound, "no such agent run was handed over")
	}
	out := newAgentRunStream(stream)
	if err := session.attach(out); err != nil {
		return session.broken(out)
	}
	go session.watch(out, &s.heldRuns)
	return session.serve(out)
}

// placed tells agentd where the run will boot and waits for its proceed:
// nothing boots until agentd has recorded the run as running.
func (s *agentRunSession) placed(p sched.AgentRunPlacement) error {
	if err := s.emit(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Placed{Placed: &scheddpb.AgentRunPlaced{Instance: p.Instance, NodeId: p.NodeID}}}); err != nil {
		return err
	}
	select {
	case <-s.proceed:
		return nil
	case <-s.cancel:
		return errAgentRunNotProceeded
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func (s *agentRunSession) hooks() sched.AgentRunHooks {
	return sched.AgentRunHooks{
		Booted: func(_ context.Context, method string, bootMs int64) error {
			return s.emit(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Booted{Booted: &scheddpb.AgentRunBooted{Method: method, BootMs: bootMs}}})
		},
		Output: func(_ context.Context, name string, chunk []byte) error {
			return s.emit(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Output{Output: &scheddpb.AgentRunOutput{Stream: name, Chunk: append([]byte(nil), chunk...)}}})
		},
		Usage: func(_ context.Context, u sched.AgentRunUsage) error {
			return s.emit(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Usage{Usage: agentRunUsageToProto(u)}})
		},
		Extend: s.extend,
	}
}

func agentRunUsageToProto(u sched.AgentRunUsage) *scheddpb.AgentRunUsage {
	return &scheddpb.AgentRunUsage{Method: int32(u.Method), Samples: int32(u.Samples), ExpectedSamples: int32(u.ExpectedSamples),
		MeasuredMs: u.MeasuredMillis, PausedMs: u.PausedMillis, PrivateMbMs: u.PrivateMBMillis,
		UnpausedPrivateMbMs: u.UnpausedPrivateMBMillis, BillableMbMs: u.BillableMBMillis, PeakPrivateMb: u.PeakPrivateMB,
		ColdBoot: u.ColdBoot, FrozenMs: u.FrozenMillis, Final: u.Final, Reading: sandboxReadingToProto(u.Reading)}
}

func sandboxReadingToProto(r *sched.SandboxReading) *scheddpb.SandboxReading {
	if r == nil {
		return nil
	}
	return &scheddpb.SandboxReading{At: timestamppb.New(r.At), StartedAt: timestamppb.New(r.StartedAt), CpuPercent: r.CPUPercent,
		CpuPeakPercent: r.CPUPeakPercent, Vcpus: int32(r.VCPUs), MemoryBytes: r.MemoryBytes, MemoryLimitBytes: r.MemoryLimitBytes,
		DiskUsedBytes: r.DiskUsedBytes, DiskTotalBytes: r.DiskTotalBytes, ReceivedBytes: r.ReceivedBytes, SentBytes: r.SentBytes,
		CpuMissing: r.CPUMissing, MemoryMissing: r.MemoryMissing}
}

func agentRunStartFromProto(start *scheddpb.AgentRunStart) (sched.AgentRunAdmission, agentrunproto.Request, error) {
	if start == nil {
		return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "the first frame must be start")
	}
	admission := sched.AgentRunAdmission{RunID: start.GetRunId(), AccountID: start.GetAccountId(), Plan: api.Plan(start.GetPlan()),
		RAMMB: int(start.GetRamMb()), VCPU: int(start.GetVcpu()), CPUMillicores: int(start.GetCpuMillicores()),
		PauseDuringModelCalls: start.GetPauseDuringModelCalls(), HistoryPeakMB: int(start.GetHistoryPeakPrivateMb()),
		DeadlineSec: int(start.GetDeadlineSec()), Attempt: int(start.GetAttempt()), AvoidNodeID: start.GetAvoidNodeId()}
	var run agentrunproto.Request
	if err := json.Unmarshal(start.GetRun(), &run); err != nil {
		return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "run is not an agent run request")
	}
	if err := run.Validate(); err != nil {
		return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "run fails the guest-boundary checks")
	}
	if !run.ValidInputKey(start.GetInputKey(), start.GetAccountId()) {
		return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "a checkout or workspace and its input drive key go together")
	}
	admission.InputKey = start.GetInputKey()
	if src, deps, pkg := start.GetContextSrcKey(), start.GetContextDepsKey(), start.GetContextPkgKey(); src != "" || deps != "" || pkg != "" || run.Context != nil {
		if run.Context == nil || !agentrunproto.ValidContextImageKey(src, start.GetAccountId(), agentrunproto.ContextImageSource) ||
			run.Context.Deps != (deps != "") || run.Context.Packages != (pkg != "") ||
			(deps != "" && !agentrunproto.ValidContextImageKey(deps, start.GetAccountId(), agentrunproto.ContextImageDeps)) ||
			(pkg != "" && !agentrunproto.ValidContextImageKey(pkg, start.GetAccountId(), agentrunproto.ContextImagePackages)) {
			return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "a context and its image keys go together")
		}
		admission.ContextSrcKey, admission.ContextDepsKey, admission.ContextPkgKey = src, deps, pkg
	}
	if !run.ValidSetupKey(start.GetSetupKey(), start.GetAccountId()) {
		return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "a setup and its image key go together")
	}
	admission.SetupKey = start.GetSetupKey()
	if key := start.GetImageKey(); key != "" {
		if !storagekey.IsSandboxTemplateLayer(key) {
			return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "image_key is not a built image")
		}
		admission.ImageKey = key
	}
	if e := start.GetEgress(); e != nil {
		// vmmd checks the names, as it does for a session.
		admission.Egress = &sched.AgentRunEgress{Allow: e.GetAllow(), CredentialsSealed: e.GetCredentialsSealed(), CredentialSet: e.GetCredentialSet()}
	}
	if relay := start.GetRelay(); relay != nil {
		admission.Relay = &sched.AgentRunRelay{RunID: start.GetRunId(), LeaseToken: relay.GetLeaseToken(), TenantID: relay.GetTenantId(),
			AgentID: relay.GetAgentId(), AgentVersion: int(relay.GetAgentVersion())}
		if !admission.Relay.Valid() {
			return sched.AgentRunAdmission{}, agentrunproto.Request{}, status.Error(codes.InvalidArgument, "relay identity is malformed")
		}
	}
	return admission, run, nil
}

// agentRunStatus maps a runner error to the status agentd branches on:
// ResourceExhausted for no capacity (queue it again), FailedPrecondition
// for a request outside the plan, and Unavailable for everything else.
func agentRunStatus(err error) error {
	var problem *api.Problem
	switch {
	case errors.As(err, &problem) && problem.Code == api.CodeCapacity:
		return status.Error(codes.ResourceExhausted, "no agent-pool node has capacity for this run")
	case errors.As(err, &problem) && problem.Code == api.CodeSandboxWorkspaceUnavailable:
		// A sandbox session whose persisted workspace could not be unpacked
		// (ADR-20261027090013 step 7): retrying cannot help it.
		return status.Error(codes.DataLoss, problem.Detail)
	case errors.As(err, &problem) && (problem.Code == api.CodeSandboxEgressProxyUnavailable || problem.Code == api.CodeSandboxCredentialBrokerUnsupported ||
		problem.Code == api.CodeSandboxDockerUnavailable || problem.Code == api.CodeSandboxPrivateUnavailable):
		// The node cannot use the session's customer egress proxy
		// (ADR-20261202083459 §3) or broker its credentials
		// (ADR-20261208174206 §6). The Problem travels so agentd ends the
		// session with that outcome; an older agentd reads
		// FailedPrecondition and ends it as rejected, never requeueing.
		return grpcerr.ToStatus(problem)
	case errors.Is(err, sched.ErrSandboxNotDetached) || errors.Is(err, sched.ErrSandboxVMEnded):
		// ADR-20261122132055 §7: the session's VM is gone; agentd ends it.
		return status.Error(codes.NotFound, "the session's VM is no longer running on its node")
	case errors.Is(err, errAgentRunNotProceeded):
		return status.Error(codes.Aborted, "the run was cancelled before it booted")
	case errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.Is(err, sched.ErrAgentRunsDisabled):
		return status.Error(codes.Unimplemented, "schedd agent runs are not enabled")
	case isAgentRunAdmissionError(err):
		return status.Error(codes.FailedPrecondition, "the run is outside the account's plan")
	}
	return status.Error(codes.Unavailable, "the agent run did not complete")
}

func isAgentRunAdmissionError(err error) bool {
	var invalid *sched.AgentRunInvalidError
	return errors.As(err, &invalid)
}

// errAgentRunNotProceeded ends a placed run that agentd cancelled, or whose
// stream broke, before it sent proceed.
var errAgentRunNotProceeded = errors.New("scheddgrpc: agent run was not told to proceed")

// latestCredit offers credit on a one-slot channel, replacing an older value
// the reader has not taken. Credit only grows, so the newest frame is the
// only one worth forwarding.
func latestCredit(ch chan time.Duration, credit time.Duration) {
	for {
		select {
		case ch <- credit:
			return
		default:
		}
		select {
		case old := <-ch:
			credit = max(credit, old)
		default:
		}
	}
}
