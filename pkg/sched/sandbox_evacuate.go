package sched

// adr: 20261122132055 §7 — a session on an agent-pool node that starts
// draining is evacuated: schedd tells agentd once, and agentd pauses a
// persistent session (it resumes elsewhere once its capture is uploaded)
// or ends another. vmmd sends the same request when it stops.

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// sandboxDrainCheckEvery is how often a session's node lifecycle is read;
// the node registry answers it without a database read.
var sandboxDrainCheckEvery = 5 * time.Second

// SandboxEvacuateNodeDraining is the reason schedd gives a draining node's
// sessions.
const SandboxEvacuateNodeDraining = "node_draining"

// sandboxNodeLeaving reports a lifecycle whose node takes no new sessions
// and is being emptied, but still runs the VMs it has.
func sandboxNodeLeaving(l state.NodeLifecycle) bool {
	switch l {
	case state.NodeLifecycleDraining, state.NodeLifecycleForceDraining, state.NodeLifecycleMaintenance, state.NodeLifecycleRetired:
		return true
	}
	return false
}

// SandboxEvacuation is a request to move a session off its node. LiveMove:
// another node stands ready to resume it as soon as it pauses.
type SandboxEvacuation struct {
	Reason   string
	LiveMove bool
}

// runSandboxWatched runs the session on nodeID and evacuates it once if the
// node starts leaving the pool while it runs, live if it can.
func (r *AgentRunner) runSandboxWatched(ctx context.Context, router sandboxRouter, nodeID string, a SandboxAdmission, spec SandboxSpec,
	hooks SandboxHooks, control <-chan SandboxControl) error {
	if hooks.Evacuate == nil {
		return router.RunSandbox(ctx, nodeID, spec, hooks, control)
	}
	watchCtx, stop := context.WithCancel(ctx)
	defer stop()
	evacuate := hooks.Evacuate
	move := r.newSandboxMove(a, nodeID, spec.Instance)
	if move != nil {
		defer move.end(ctx)
		if paused := hooks.Paused; paused != nil {
			hooks.Paused = func(ctx context.Context, p SandboxPaused) error {
				p.HeldNodeID = move.handOver(ctx, p)
				// The resume asks for the room itself.
				move.end(ctx)
				return paused(ctx, p)
			}
		}
	}
	go r.watchSandboxNode(watchCtx, nodeID, move, evacuate)
	return router.RunSandbox(ctx, nodeID, spec, hooks, control)
}

func (r *AgentRunner) watchSandboxNode(ctx context.Context, nodeID string, move *sandboxMove, evacuate func(context.Context, SandboxEvacuation) error) {
	tick := time.NewTicker(sandboxDrainCheckEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		n, ok := r.engine.breakerNode(ctx, nodeID)
		if !ok || !sandboxNodeLeaving(n.Lifecycle) {
			continue
		}
		live := move != nil && move.prepare(ctx)
		if err := evacuate(ctx, SandboxEvacuation{Reason: SandboxEvacuateNodeDraining, LiveMove: live}); err != nil && ctx.Err() == nil && r.engine.log != nil {
			r.engine.log.Warn("sched: evacuate sandbox from a draining node", "node_id", nodeID, "err", err)
		}
		if live {
			move.refresh(ctx)
		}
		return
	}
}
