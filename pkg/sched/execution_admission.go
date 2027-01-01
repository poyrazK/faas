package sched

// adr: 171 — amendment 8: code runs reserve their node's memory and CPU.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// executionCapacityRetryInterval spaces the reservation attempts of a claimed
// run whose node has no memory free.
const executionCapacityRetryInterval = 250 * time.Millisecond

// ExecutionAdmitter reserves a run's machine on its node before the VM starts.
// The returned release is called once the VM is gone.
type ExecutionAdmitter interface {
	AdmitExecution(context.Context, ExecutionRestoreRequest) (release func(), err error)
}

// WithAdmission makes every run reserve node capacity before it restores. Nil
// starts runs unreserved, as tests of the lease machinery do.
func (c *ExecutionCoordinator) WithAdmission(admitter ExecutionAdmitter) *ExecutionCoordinator {
	if c != nil {
		c.admitter = admitter
	}
	return c
}

// activeNodeLister lists the nodes that may claim a queued run.
type activeNodeLister interface {
	ActiveComputeNodes(ctx context.Context) ([]state.ComputeNode, error)
}

// WithRestartNotices stops claims while nodeID's vmmd restarts under a notice
// and another node can take the queued runs: the stopping vmmd finishes the
// ones it has (ADR-171 amendment 16).
func (c *ExecutionCoordinator) WithRestartNotices(notices *RestartNotices, nodeID string, nodes activeNodeLister) *ExecutionCoordinator {
	if c != nil {
		c.restartNotices, c.restartNodeID, c.restartNodes = notices, nodeID, nodes
	}
	return c
}

// leaveRunsToOthers reports whether this node should claim nothing now. The
// only node left keeps claiming: a run's deadline passes in the queue too, and
// its stopping vmmd still takes the runs that end before it does.
func (c *ExecutionCoordinator) leaveRunsToOthers(ctx context.Context) bool {
	if c.restartNodes == nil || !c.restartNotices.Active(ctx, c.restartNodeID) {
		return false
	}
	nodes, err := c.restartNodes.ActiveComputeNodes(ctx)
	if err != nil {
		return false
	}
	return slices.ContainsFunc(nodes, func(n state.ComputeNode) bool {
		return n.ID != c.restartNodeID && n.Active && (n.Lifecycle == "" || n.Lifecycle.IsAdmitting()) &&
			!c.restartNotices.Active(ctx, n.ID)
	})
}

// AdmitExecution books a code run VM in the node ledger: its memory plus the
// VM overhead, its vCPUs and its CPU quota (invariant 2).
func (e *Engine) AdmitExecution(ctx context.Context, request ExecutionRestoreRequest) (func(), error) {
	limits, err := e.resolveNodeAdmission(ctx, request.NodeID)
	if err != nil {
		return nil, fmt.Errorf("sched: admit execution %s: resolve node %s: %w", request.ID, request.NodeID, err)
	}
	admission := Request{
		Instance: request.ID, Plan: request.Plan, Kind: KindExecution,
		RAMMB: request.MemSizeMiB, VCPU: request.VcpuCount, CPUMillicores: request.CPUMillicores,
		NodeID: request.NodeID, NodeCeilingMB: limits.ceilingMB,
		VCPUBudget: limits.vcpuBudget, CPUBudgetMillicores: limits.cpuBudgetMillicores,
	}
	reserveExecutionCPUBoost(&admission, request, time.Now())
	if err := e.ledger.Admit(admission); err != nil {
		return nil, fmt.Errorf("sched: admit execution %s: %w", request.ID, err)
	}
	return func() { e.ledger.Release(request.ID) }, nil
}

// reserveExecutionCPUBoost books the extra CPU a boosted Run may use while it
// starts (ADR-171 amendment 14).
func reserveExecutionCPUBoost(admission *Request, request ExecutionRestoreRequest, now time.Time) {
	if !request.StartupCPUBoost {
		return
	}
	admission.CPUStartupBoostMillicores = startupCPUBoostQuota(request.CPUMillicores)
	admission.CPUStartupBoostUntil = now.Add(api.ExecutionCPUBoostReservation)
}

// admitExecution reserves the run's machine, waiting for node memory until ctx
// ends (the run's deadline or its cancellation). The lease monitor keeps the
// claim alive meanwhile.
func (c *ExecutionCoordinator) admitExecution(ctx context.Context, request ExecutionRestoreRequest) (func(), error) {
	if c.admitter == nil {
		return func() {}, nil
	}
	waiting := false
	for {
		release, err := c.admitter.AdmitExecution(ctx, request)
		if err == nil {
			return release, nil
		}
		if customerCapacityProblem(err) == nil {
			return nil, err
		}
		if !waiting {
			waiting = true
			c.log.Warn("schedd: execution waits for node capacity", "execution_id", request.ID, "memory_mb", request.MemSizeMiB)
		}
		if !waitExecutionInterval(ctx, executionCapacityRetryInterval) {
			return nil, errors.Join(err, ctx.Err())
		}
	}
}

// executionDiskRetryInterval spaces the restore attempts of a Run whose node
// is short of disk.
const executionDiskRetryInterval = 2 * time.Second

// restoreExecution starts the Run's VM. A node below its free-disk floor
// refuses before anything runs, so the Run waits for room until ctx ends, as
// it does for memory (ADR-171 amendment 15).
func (c *ExecutionCoordinator) restoreExecution(ctx context.Context, request ExecutionRestoreRequest) (ExecutionSession, error) {
	waiting := false
	for {
		session, err := c.backend.Restore(ctx, request)
		var problem *api.Problem
		if err == nil || !errors.As(err, &problem) || problem.Code != api.CodeCapacity {
			return session, err
		}
		if !waiting {
			waiting = true
			c.log.Warn("schedd: execution waits for node disk", "execution_id", request.ID, "disk_mb", request.Limits.EphemeralDiskMB)
		}
		if !waitExecutionInterval(ctx, executionDiskRetryInterval) {
			return nil, errors.Join(err, ctx.Err())
		}
	}
}

// claimTurn lets one idle worker per class poll the queue at a time. Without
// it every idle worker polls, so the pool's size would multiply the store's
// idle query rate.
type claimTurn chan struct{}

func newClaimTurn() claimTurn { return make(claimTurn, 1) }

func (t claimTurn) take(ctx context.Context) bool {
	select {
	case t <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (t claimTurn) pass() { <-t }

func (c *ExecutionCoordinator) runWorker(ctx context.Context, class api.ExecutionClass, turn claimTurn) {
	for {
		claim, ok := c.nextClaim(ctx, class, turn)
		if !ok {
			return
		}
		if err := c.processClaim(ctx, claim); err != nil {
			c.logWorkerFailure(err)
			if !waitExecutionInterval(ctx, c.config.PollInterval) {
				return
			}
		}
	}
}

// nextClaim polls until it claims a run, holding the turn throughout; false
// means ctx ended.
func (c *ExecutionCoordinator) nextClaim(ctx context.Context, class api.ExecutionClass, turn claimTurn) (state.ExecutionClaim, bool) {
	if !turn.take(ctx) {
		return state.ExecutionClaim{}, false
	}
	defer turn.pass()
	for ctx.Err() == nil {
		if c.leaveRunsToOthers(ctx) {
			if !waitExecutionInterval(ctx, max(c.config.PollInterval, restartNoticeRetryEvery)) {
				break
			}
			continue
		}
		claim, claimed, err := c.claimForClass(ctx, class)
		if err == nil && claimed {
			return claim, true
		}
		if err != nil {
			c.logWorkerFailure(err)
		}
		if !waitExecutionInterval(ctx, c.config.PollInterval) {
			break
		}
	}
	return state.ExecutionClaim{}, false
}

func (c *ExecutionCoordinator) logWorkerFailure(err error) {
	if !errors.Is(err, context.Canceled) && !errors.Is(err, state.ErrExecutionLeaseLost) {
		c.log.Warn("schedd: execution worker failed", "error_class", executionErrorClass(err))
	}
}
