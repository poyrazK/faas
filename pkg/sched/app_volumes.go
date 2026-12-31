package sched

// adr: 20261228093500 §3 — the named volumes an app reads. Every boot of a
// deployment carries the versions its creation fixed, in one order, because a
// snapshot knows its drives by position. Before a deployment's first boot the
// versions are copied to a few nodes, outside the app lock and with no
// instance booked: a large volume takes longer than any boot may.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	errAppVolumesPreparing = errors.New("sched: the deployment's volumes are still being copied to a node")
	// errAppVolumesUnsupported is an older vmmd, or a node whose cache is off.
	errAppVolumesUnsupported = errors.New("sched: the node boots no app with volumes")
	errAppVolumesNoRoom      = errors.New("sched: the node has no room for the deployment's volumes")
)

const (
	// volumeNodesReadyWait is how long a prime, which holds a prime slot,
	// waits for a node to say it has the volumes. A longer copy is waited
	// for outside the slot (awaitDeploymentVolumes).
	volumeNodesReadyWait = 2 * time.Second
	// volumeNodesGrace is what the first node that has them waits for others.
	volumeNodesGrace = 200 * time.Millisecond
	// volumesPrimeRetry spaces the tries to prime after the copy, while the
	// prime that asked for it still ends.
	volumesPrimeRetry = 250 * time.Millisecond
	volumesPrimeTries = 8
)

// DeploymentVolumeReader lists the volume versions a deployment reads, in
// the order they attach.
type DeploymentVolumeReader interface {
	DeploymentVolumes(ctx context.Context, deploymentID string) ([]agentstore.DeploymentVolume, error)
}

// appVolumePreparer copies versions to a node.
type appVolumePreparer interface {
	PrepareAppVolumes(ctx context.Context, nodeID, accountID string, vols []agentstore.DeploymentVolume) error
}

// WithDeploymentVolumes boots deployments with the volumes they read. Without
// it no deployment has any.
func (e *Engine) WithDeploymentVolumes(r DeploymentVolumeReader) *Engine {
	e.volumes = r
	return e
}

func (e *Engine) deploymentVolumes(ctx context.Context, deploymentID string) ([]agentstore.DeploymentVolume, error) {
	if e.volumes == nil {
		return nil, nil
	}
	vols, err := e.volumes.DeploymentVolumes(ctx, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("sched: volumes of deployment %s: %w", deploymentID, err)
	}
	return vols, nil
}

type volumeNodesKey struct{}

// volumeNodes are the nodes prepareDeploymentVolumes found the copies on.
func volumeNodes(ctx context.Context) []string {
	nodes, _ := ctx.Value(volumeNodesKey{}).([]string)
	return nodes
}

// prepareDeploymentVolumes copies what the deployment reads to its app's node
// and others, api.AppVolumeCopyNodes in all, and waits up to wait for one to
// have it. A node goes on copying after the wait. The ctx it returns tells
// Prime which nodes have it.
func (e *Engine) prepareDeploymentVolumes(ctx context.Context, appID, deploymentID string, wait time.Duration) (context.Context, error) {
	vols, err := e.deploymentVolumes(ctx, deploymentID)
	if err != nil || len(vols) == 0 {
		return ctx, err
	}
	app, err := e.store.AppByID(ctx, appID)
	if err != nil {
		return ctx, fmt.Errorf("sched: prepare volumes: %w", err)
	}
	if !e.ownsApp(app) {
		return ctx, nil // Prime leaves it to its owner too.
	}
	preparer, ok := e.vmm.(appVolumePreparer)
	if !ok {
		return ctx, volumesNotPlaced(errAppVolumesUnsupported)
	}
	nodes, err := e.store.ActiveComputeNodes(ctx)
	if err != nil {
		return ctx, fmt.Errorf("sched: prepare volumes: %w", err)
	}
	ids := make([]string, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.ID)
	}
	slices.Sort(ids)
	pin := e.deploymentVolumePins.get(deploymentID)
	ids = nodesFirst(ids, pin, app.NodeID)
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	type answer struct {
		node string
		err  error
	}
	answers := make(chan answer, len(ids))
	ask := func(node string) {
		answers <- answer{node, preparer.PrepareAppVolumes(waitCtx, e.nodeForRoute(node), app.AccountID, vols)}
	}
	asked := min(len(ids), api.AppVolumeCopyNodes)
	if len(ids) > 0 && ids[0] == pin {
		asked = 1 // the others have the volumes but no room for the app
	}
	for _, id := range ids[:asked] {
		go ask(id)
	}
	failed, pending := errAppVolumesUnsupported, false
	var ready []string
	var others <-chan time.Time
	for pendingAnswers := asked; pendingAnswers > 0; pendingAnswers-- {
		var a answer
		select {
		case a = <-answers:
		case <-others:
			return context.WithValue(ctx, volumeNodesKey{}, ready), nil
		}
		if a.err == nil {
			// Another node that has the copies too says so at once.
			ready, others = append(ready, a.node), time.After(volumeNodesGrace)
			continue
		}
		e.log.Info("sched: volumes not on node yet", "deployment", deploymentID, "node", a.node, "err", a.err)
		switch {
		case errors.Is(a.err, errAppVolumesUnsupported), errors.Is(a.err, errAppVolumesNoRoom):
			if errors.Is(a.err, errAppVolumesNoRoom) {
				failed = a.err
			}
			// This node never will; another may.
			if asked < len(ids) {
				go ask(ids[asked])
				asked++
				pendingAnswers++
			}
		default:
			pending = true
		}
	}
	switch {
	case len(ready) > 0:
		return context.WithValue(ctx, volumeNodesKey{}, ready), nil
	case pending || len(ids) == 0:
		return ctx, errAppVolumesPreparing
	}
	return ctx, volumesNotPlaced(failed)
}

// nodesFirst moves the named nodes, those of ids, to the front in order.
func nodesFirst(ids []string, first ...string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range append(first, ids...) {
		if slices.Contains(ids, id) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// copyVolumesElsewhere reports whether a prime refused because the nodes with
// its volumes are full can go to another node, and has the next
// prepareDeploymentVolumes copy them there. Prime recovery makes that one, so
// a fleet that stays full is asked once a minute.
func (e *Engine) copyVolumesElsewhere(ctx context.Context, r Request, deploymentID string, placeErr error) bool {
	if len(r.VolumeNodeIDs) == 0 || !isCapacityProblem(placeErr) && !errors.Is(placeErr, state.ErrNodeCapacity) {
		return false
	}
	r.ExcludeNodeIDs = append(slices.Clone(r.ExcludeNodeIDs), r.VolumeNodeIDs...)
	r.VolumeNodeIDs = nil
	p, err := e.choosePlacementLocked(ctx, r)
	if err != nil {
		return false
	}
	e.log.Info("sched: nodes with the deployment's volumes are full; copying them to another", "deployment", deploymentID, "node", p.NodeID)
	e.deploymentVolumePins.set(deploymentID, p.NodeID)
	return true
}

// volumesNotPlaced is the deployment's failure when no node can hold what
// it reads.
func volumesNotPlaced(cause error) error {
	return fmt.Errorf("%w: %w", api.ErrAppVolumesNotPlaced(), cause)
}

// primeAwaitsVolumes reports whether a deployment whose volumes are still
// being copied keeps waiting: prime recovery asks again.
func (e *Engine) primeAwaitsVolumes(ctx context.Context, deploymentID string, cause error) bool {
	if !errors.Is(cause, errAppVolumesPreparing) {
		return false
	}
	dep, err := e.store.DeploymentByID(ctx, deploymentID)
	if err != nil || dep.Status != state.DeploySnapshotting {
		return false
	}
	var stage state.StageState
	if json.Unmarshal(dep.StageState, &stage) != nil || stage.Current != state.StageSnapshotPrepare || stage.CurrentStartedAt == nil {
		return false
	}
	return e.clockNow().Sub(*stage.CurrentStartedAt) < api.AppVolumePrepareMaxWait
}

// awaitDeploymentVolumes waits outside the prime slots for a node to have the
// deployment's volumes, then primes it. Dropped or timed out, prime recovery
// asks again.
func (l *Loop) awaitDeploymentVolumes(ctx context.Context, appID, deploymentID string) {
	key := appID + "\x00" + deploymentID
	l.submitWork(workPrimeVolumes, key, func() {
		if _, err := l.engine.prepareDeploymentVolumes(ctx, appID, deploymentID, api.AppVolumePrimeWait); err != nil {
			if !errors.Is(err, errAppVolumesPreparing) {
				l.finishFailedPrime(ctx, appID, deploymentID, 0, err)
			}
			return
		}
		for range volumesPrimeTries {
			if l.dispatchPrime(ctx, appID, deploymentID) != "coalesced" {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(volumesPrimeRetry):
			}
		}
	})
}

func appVolumesToProto(vols []agentstore.DeploymentVolume) []*vmmdpb.AppVolume {
	if len(vols) == 0 {
		return nil
	}
	out := make([]*vmmdpb.AppVolume, len(vols))
	for i, v := range vols {
		out[i] = &vmmdpb.AppVolume{VolumeId: v.VolumeID, VersionId: v.VersionID, MountPath: v.MountPath}
	}
	return out
}

// requireAppVolumeSupport refuses to boot an app with volumes on a vmmd that
// would boot it without them.
func (c *VMMClient) requireAppVolumeSupport(ctx context.Context, app AppSpec) error {
	if len(app.Volumes) == 0 {
		return nil
	}
	resp, err := c.cli.Ping(ctx, &vmmdpb.PingRequest{})
	if err != nil {
		return fmt.Errorf("sched: verify volume support: %w", liftErr(err))
	}
	if !resp.GetSupportsAppVolumes() {
		return errAppVolumesUnsupported
	}
	return nil
}

// PrepareAppVolumes makes versions files on the client's node.
func (c *VMMClient) PrepareAppVolumes(ctx context.Context, accountID string, vols []agentstore.DeploymentVolume) error {
	_, err := c.cli.PrepareAppVolumes(ctx, &vmmdpb.PrepareAppVolumesRequest{AccountId: accountID, Volumes: appVolumesToProto(vols)})
	switch status.Code(err) {
	case codes.OK:
		return nil
	case codes.Unimplemented:
		return errAppVolumesUnsupported
	case codes.ResourceExhausted:
		return errAppVolumesNoRoom
	}
	return liftErr(err)
}

// PrepareAppVolumes makes versions files on nodeID.
func (r *VMMRouter) PrepareAppVolumes(ctx context.Context, nodeID, accountID string, vols []agentstore.DeploymentVolume) error {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return err
	}
	preparer, ok := cli.(interface {
		PrepareAppVolumes(context.Context, string, []agentstore.DeploymentVolume) error
	})
	if !ok {
		return errAppVolumesUnsupported
	}
	return preparer.PrepareAppVolumes(ctx, accountID, vols)
}
