package sched

// adr: 20261218142233 §8 — copies of a new tool version's capture. schedd
// picks the nodes, since it alone knows which take sessions; each vmmd
// fetches the capture from the shared store itself.

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// SandboxCaptureCopy names an uploaded session capture to copy to the agent
// nodes besides NodeID, which took it.
type SandboxCaptureCopy struct {
	AccountID  string
	StorageKey string
	NodeID     string
	// RAMMB, VCPU and Base are those of the sessions that start from it.
	RAMMB, VCPU int
	Base        string
}

// SandboxCaptureCopied counts the nodes that fetched the capture, had it
// already, or did neither.
type SandboxCaptureCopied struct{ Copied, Held, Failed int }

type sandboxCaptureCopyRouter interface {
	CopySandboxCapture(ctx context.Context, nodeID, accountID, storageKey string) (fetched int, err error)
}

// CopySandboxCapture has at most SandboxCaptureCopyNodesMax other agent
// nodes that could restore the capture fetch it, all at once. Each has
// SandboxCaptureCopySec, so a hung node never hides the others' results.
func (r *AgentRunner) CopySandboxCapture(ctx context.Context, c SandboxCaptureCopy) (SandboxCaptureCopied, error) {
	router, ok := r.router.(sandboxCaptureCopyRouter)
	if !ok {
		return SandboxCaptureCopied{}, api.NewProblem(501, api.CodeNotImplemented, "Capture copies unavailable", "the vmmd router does not copy captures")
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		out SandboxCaptureCopied
	)
	for _, n := range r.captureCopyNodes(ctx, c) {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, time.Duration(api.SandboxCaptureCopySec)*time.Second)
			defer cancel()
			fetched, err := router.CopySandboxCapture(ctx, n.ID, c.AccountID, c.StorageKey)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err != nil:
				out.Failed++
				slog.Default().Warn("sched: sandbox capture not copied", "node", n.ID, "storage_key", c.StorageKey, "err", err)
			case fetched > 0:
				out.Copied++
			default:
				out.Held++
			}
		})
	}
	wg.Wait()
	return out, nil
}

// captureCopyNodes are the nodes to copy c to: active agent nodes with the
// capture node's CPU, since another CPU cannot restore its memory
// (ADR-20261024225612), that take the shape and base of its sessions.
// They come in random order, so a big pool shares the copies.
func (r *AgentRunner) captureCopyNodes(ctx context.Context, c SandboxCaptureCopy) []state.ComputeNode {
	active := r.engine.activeNodesForCPU(ctx)
	pool := agentPoolNodes(active, r.pool)
	if (SandboxAdmission{RAMMB: c.RAMMB, VCPU: c.VCPU}).large() {
		pool = agentPoolNodes(pool, r.largePool)
	}
	if c.Base != "" {
		pool = agentPoolNodes(pool, r.basePool)
	}
	cpu, known := "", false
	for _, n := range active {
		if n.ID == c.NodeID {
			cpu, known = state.SnapshotCPUPlatform(n.CPUTemplate, n.CPUModel), true
		}
	}
	nodes := slices.DeleteFunc(pool, func(n state.ComputeNode) bool {
		return n.ID == c.NodeID || known && state.SnapshotCPUPlatform(n.CPUTemplate, n.CPUModel) != cpu
	})
	rand.Shuffle(len(nodes), func(i, j int) { nodes[i], nodes[j] = nodes[j], nodes[i] })
	return nodes[:min(len(nodes), api.SandboxCaptureCopyNodesMax)]
}

type sandboxCaptureCopyClient interface {
	CopySandboxCapture(ctx context.Context, accountID, storageKey string) (int, error)
}

// CopySandboxCapture asks nodeID's vmmd to fetch a session capture.
func (r *VMMRouter) CopySandboxCapture(ctx context.Context, nodeID, accountID, storageKey string) (int, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return 0, err
	}
	copier, ok := cli.(sandboxCaptureCopyClient)
	if !ok {
		return 0, api.NewProblem(501, api.CodeNotImplemented, "Capture copies unavailable", "vmmd client does not copy captures")
	}
	return copier.CopySandboxCapture(ctx, accountID, storageKey)
}

// CopySandboxCapture has this vmmd fetch a session capture into its cache.
func (c *VMMClient) CopySandboxCapture(ctx context.Context, accountID, storageKey string) (int, error) {
	if c == nil || c.cli == nil {
		return 0, errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.CopySandboxCapture(wire.WithCorrelationOutgoing(ctx, fields),
		&vmmdpb.CopySandboxCaptureRequest{AccountId: accountID, StorageKey: storageKey})
	if err != nil {
		return 0, liftErr(err)
	}
	return int(resp.GetFetched()), nil
}
