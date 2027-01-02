package sched

// adr: 20261231023000 — before it places a session with volumes, schedd asks
// the pool's nodes whether they have the disk for them, so a full node does
// not refuse a session another one has room for.

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

// sandboxVolumeRoomWait is how long the nodes have to answer. One that does
// not is tried as before: it refuses the session itself when it is full.
const sandboxVolumeRoomWait = time.Second

type sandboxVolumeRoomRouter interface {
	SandboxVolumeRoom(ctx context.Context, nodeID string, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error)
}

type sandboxVolumeRoomClient interface {
	SandboxVolumeRoom(ctx context.Context, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error)
}

// admitWithVolumes is admit on a node with the disk for a's volumes. When no
// such node takes the session, any may be asked: a full one refuses it for
// capacity and counts the refusal.
func (r *AgentRunner) admitWithVolumes(ctx context.Context, a SandboxAdmission, req Request) (AgentRunPlacement, func(), error) {
	if full := r.nodesWithoutVolumeRoom(ctx, a, req); len(full) > 0 {
		elsewhere := req
		elsewhere.ExcludeNodeIDs = append(slices.Clone(req.ExcludeNodeIDs), full...)
		placement, release, err := r.admit(ctx, elsewhere)
		if err == nil {
			slog.Default().Info("sched: sandbox placed past nodes without disk for its volumes",
				"sandbox_id", a.SandboxID, "node", placement.NodeID, "full_nodes", full)
		}
		if err == nil || !isCapacityProblem(err) {
			return placement, release, err
		}
	}
	return r.admit(ctx, req)
}

// nodesWithoutVolumeRoom lists the pool's nodes that say a's volumes do not
// fit. A node the session cannot do without is never one.
func (r *AgentRunner) nodesWithoutVolumeRoom(ctx context.Context, a SandboxAdmission, req Request) []string {
	router, ok := r.router.(sandboxVolumeRoomRouter)
	if !ok || a.Volume.GB == 0 && len(a.NamedVolumes) == 0 || a.Resume != nil && a.Resume.RequireNode {
		return nil
	}
	pool := req.agentPool
	if pool == nil {
		pool = r.pool
	}
	nodes := agentPoolNodes(r.engine.activeNodesForCPU(ctx), pool)
	if req.basePool != nil {
		nodes = agentPoolNodes(nodes, req.basePool)
	}
	if len(nodes) < 2 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, sandboxVolumeRoomWait)
	defer cancel()
	ask := &vmmdpb.SandboxVolumeRoomRequest{AccountId: a.AccountID, SandboxId: a.SandboxID,
		VolumeBackupId: a.Volume.StoredBackupID,
		VolumeGb:       int32(a.Volume.GB), NamedVolumes: namedVolumesToVMMProto(a.NamedVolumes)} //nolint:gosec // G115: bounded volume size.
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		full []string
	)
	for _, n := range nodes {
		if n.ID == a.Volume.NodeID && a.Volume.BackupID != a.Volume.StoredBackupID {
			continue // Its newest backup is only there until the upload lands.
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			room, err := router.SandboxVolumeRoom(ctx, n.ID, ask)
			if err != nil || room.GetFits() {
				return
			}
			if n.ID == a.Volume.NodeID && !room.GetVolumeStored() {
				return // Its copy may hold files no recorded backup does.
			}
			mu.Lock()
			defer mu.Unlock()
			full = append(full, n.ID)
		}()
	}
	wg.Wait()
	return full
}

// SandboxVolumeRoom asks nodeID's vmmd whether a session's volumes fit, and
// if not, whether the session can do without the node's copy.
func (r *VMMRouter) SandboxVolumeRoom(ctx context.Context, nodeID string, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	volumes, ok := cli.(sandboxVolumeRoomClient)
	if !ok {
		return nil, api.NewProblem(501, api.CodeNotImplemented, "Sandbox volumes unavailable", "vmmd client does not support sandbox volumes")
	}
	return volumes.SandboxVolumeRoom(ctx, req)
}

// SandboxVolumeRoom asks this vmmd whether a session's volumes fit its node.
func (c *VMMClient) SandboxVolumeRoom(ctx context.Context, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	if c == nil || c.cli == nil {
		return nil, errors.New("sched: nil vmmd sandbox client")
	}
	fields, _ := wire.FromContext(ctx)
	resp, err := c.cli.SandboxVolumeRoom(wire.WithCorrelationOutgoing(ctx, fields), req)
	if err != nil {
		return nil, liftErr(err)
	}
	return resp, nil
}
