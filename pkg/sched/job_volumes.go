package sched

// adr: 20261228093500 §4 — the named volumes a job attaches. A run's versions
// are copied to a node before its task takes an instance, so a large volume
// holds no memory. A run that writes has the volume's one writer lease from
// its first attempt until it ends. After the attempt succeeds its VM stops,
// then vmmd stores what it wrote, and only then is the task succeeded.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	// errJobVolumeBusy: another run, session or upload has the volume.
	errJobVolumeBusy = errors.New("sched: the volume the job writes is in use")
	// errJobVolumesPreparing: a node is still copying what the run reads.
	errJobVolumesPreparing = errors.New("sched: the job's volumes are still being copied to a node")
	// errJobVolumesNotPlaced: no node can hold what the run reads.
	errJobVolumesNotPlaced = errors.New("sched: no node can hold the job's volumes")
	// errJobVolumeVersionGone: the version was deleted after the run ended,
	// and the run was opened again.
	errJobVolumeVersionGone = errors.New("sched: a volume version the run reads was deleted")
	// errJobVolumeDeleted: the volume a retried run writes was deleted.
	errJobVolumeDeleted = errors.New("sched: the volume the job writes was deleted")
	// errJobVolumeUnsaved: only one node has the last writer's last writes.
	errJobVolumeUnsaved = errors.New("sched: the volume the job writes has unsaved writes")
	// errJobVolumeLost: the node has no copy to publish any more.
	errJobVolumeLost = errors.New("sched: the node no longer has the volume the job wrote")
	// errJobVolumeAttemptEnded: the attempt lost its task or its run ended
	// while the volume was being stored.
	errJobVolumeAttemptEnded = errors.New("sched: the attempt that wrote the volume no longer has the task")
)

const (
	// jobVolumeReadyWait is how long dispatch, which is serial, waits for a
	// node to say it has a run's versions.
	jobVolumeReadyWait = time.Second
	// How long a queued task then waits for its next try.
	jobVolumePreparingDefer = 3 * time.Second
	jobVolumeBusyDefer      = 10 * time.Second
	jobVolumeNoNodeDefer    = time.Minute
	// jobVolumePublishRetry spaces the tries to store one volume.
	jobVolumePublishRetry = 5 * time.Second
	// jobVolumeLeaseSlack is what the task's lease outlasts the publication.
	jobVolumeLeaseSlack = 2 * time.Minute
	// jobVolumePinsMax bounds the runs dispatch remembers a node for.
	jobVolumePinsMax = 1024
)

// JobVolumeStore holds the volumes of job runs.
type JobVolumeStore interface {
	JobRunVolumes(ctx context.Context, runID string) ([]agentstore.JobRunVolume, error)
	TakeJobVolumeWriter(ctx context.Context, runID, volumeID string) (base string, err error)
	BeginJobVolumePublish(ctx context.Context, a agentstore.JobAttempt, output json.RawMessage, lease time.Duration) (agentstore.JobVolumePublication, error)
	RecordJobVolumeVersion(ctx context.Context, a agentstore.JobAttempt, v agentstore.JobVolumeVersion) (bool, error)
	PublishingJobAttempts(ctx context.Context, limit int) ([]agentstore.PublishingJobAttempt, error)
}

// JobVmmVolume is a volume a job VM attaches.
type JobVmmVolume struct {
	VolumeID  string
	VersionID string // empty: an empty volume, for a writer
	MountPath string
	Write     bool
	SizeGB    int
}

// JobVolumePublishSpec names the version a stopped job's volume becomes.
type JobVolumePublishSpec struct {
	NodeID, InstanceID, AccountID string
	VolumeID, VersionID           string
}

// jobVolumeVMM stores or drops what a stopped job wrote.
type jobVolumeVMM interface {
	PublishJobVolume(ctx context.Context, spec JobVolumePublishSpec) (agentstore.JobVolumeVersion, error)
	DropJobVolume(ctx context.Context, nodeID, accountID, instanceID string) error
}

// jobVolumePins remembers the node that copies a queued run's volumes, so
// the next try goes there again.
type jobVolumePins struct {
	mu    sync.Mutex
	nodes map[string]string
}

func (p *jobVolumePins) get(runID string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.nodes[runID]
}

// set remembers node for the run; an empty node forgets it.
func (p *jobVolumePins) set(runID, node string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if node == "" {
		delete(p.nodes, runID)
		return
	}
	// Runs cancelled while queued stay; forgetting one costs a second copy.
	if p.nodes == nil || len(p.nodes) >= jobVolumePinsMax {
		p.nodes = map[string]string{}
	}
	p.nodes[runID] = node
}

// WithJobVolumes runs jobs with the volumes they attach. Without it no job
// has any.
func (e *Engine) WithJobVolumes(s JobVolumeStore) *Engine {
	e.jobVolumes = s
	return e
}

// claimJobRunVolumes is what the run's next attempt attaches. A run that
// writes takes the volume's writer lease and reads the newest version.
func (e *Engine) claimJobRunVolumes(ctx context.Context, runID string) ([]JobVmmVolume, error) {
	if e.jobVolumes == nil {
		return nil, nil
	}
	vols, err := e.jobVolumes.JobRunVolumes(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("sched: volumes of job run %s: %w", runID, err)
	}
	out := make([]JobVmmVolume, 0, len(vols))
	for _, v := range vols {
		version := v.VersionID
		if v.Writes() {
			version, err = e.jobVolumes.TakeJobVolumeWriter(ctx, runID, v.VolumeID)
			switch {
			case errors.Is(err, agentstore.ErrNamedVolumeInUse), errors.Is(err, agentstore.ErrNamedVolumeCopying), errors.Is(err, agentstore.ErrNamedVolumeUploading):
				return nil, fmt.Errorf("%w: %w", errJobVolumeBusy, err)
			case errors.Is(err, agentstore.ErrNamedVolumeNotFound):
				return nil, fmt.Errorf("%w: volume %s", errJobVolumeDeleted, v.Name)
			case errors.Is(err, agentstore.ErrNamedVolumeUnsaved):
				return nil, fmt.Errorf("%w: volume %s", errJobVolumeUnsaved, v.Name)
			case err != nil:
				return nil, fmt.Errorf("sched: take volume %s for job run %s: %w", v.VolumeID, runID, err)
			}
		} else if !v.Stored {
			return nil, fmt.Errorf("%w: volume %s", errJobVolumeVersionGone, v.Name)
		}
		out = append(out, JobVmmVolume{VolumeID: v.VolumeID, VersionID: version, MountPath: v.MountPath, Write: v.Writes(), SizeGB: v.SizeGB})
	}
	return out, nil
}

// jobVolumeRefusal tells the customer why a task can never start with its
// volumes as they are; empty for any other error.
func jobVolumeRefusal(err error) string {
	switch {
	case errors.Is(err, errJobVolumeVersionGone):
		return "A volume version this run reads was deleted. Start a new run to read the newest version."
	case errors.Is(err, errJobVolumeDeleted):
		return "The volume this run writes was deleted. Attach another volume to the job and start a new run."
	case errors.Is(err, errJobVolumeUnsaved):
		return "The volume this run writes has a sandbox's last writes that are not stored in a version, and a job would write over them. " +
			"Start a sandbox that attaches the volume read-write and close it to store them, or roll the volume back to a version to give them up. Then start the job again."
	}
	return ""
}

// settleRefusedJob ends a queued task whose volumes keep it from ever
// starting.
func (e *Engine) settleRefusedJob(ctx context.Context, runID string, taskIndex int, cause error) {
	reason := jobVolumeRefusal(cause)
	if reason == "" {
		return
	}
	err := e.store.JobTaskMarkTerminal(ctx, runID, taskIndex, "failed", 1, "user_error", reason, e.clockNow())
	if errors.Is(err, state.ErrOperationStaleAttempt) {
		// A customer operation's task settles only by its claim or a cancel.
		err = e.store.JobTaskCancel(ctx, runID, taskIndex)
	}
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		e.log.Warn("sched: could not end a job task its volumes refuse", "run", runID, "task", taskIndex, "err", err)
	}
}

// placeJob chooses the task's node. One that attaches volumes goes to a node
// that has their versions; dispatch asks again while a node copies them.
func (e *Engine) placeJob(ctx context.Context, req Request, runID, accountID string, vols []JobVmmVolume) (Placement, error) {
	if len(vols) == 0 {
		return e.choosePlacementLocked(ctx, req)
	}
	preparer, ok := e.vmm.(appVolumePreparer)
	if !ok {
		return Placement{}, errJobVolumesNotPlaced
	}
	var versions []agentstore.DeploymentVolume
	for _, v := range vols {
		if v.VersionID != "" {
			versions = append(versions, agentstore.DeploymentVolume{VolumeID: v.VolumeID, VersionID: v.VersionID, MountPath: v.MountPath})
		}
	}
	req.PendingLayerNodeID = e.jobVolumePins.get(runID)
	var refused error
	if full := e.jobVolumeFullNodes.get(runID); full != "" {
		// Once: with no other node the try after this one may go there.
		e.jobVolumeFullNodes.set(runID, "")
		refused = errAppVolumesNoRoom
		req.PendingLayerNodeID = ""
		req.ExcludeNodeIDs = append(req.ExcludeNodeIDs, full)
	}
	for {
		placement, err := e.choosePlacementLocked(ctx, req)
		if err != nil && isCapacityProblem(err) && req.PendingLayerNodeID != "" {
			// The node that has the copies is full.
			req.PendingLayerNodeID = ""
			continue
		}
		if err != nil {
			if refused != nil {
				return Placement{}, fmt.Errorf("%w: %w", errJobVolumesNotPlaced, refused)
			}
			return Placement{}, err
		}
		// An empty list asks whether the node attaches volumes at all.
		waitCtx, cancel := context.WithTimeout(ctx, jobVolumeReadyWait)
		if err = e.jobVolumeRoom(waitCtx, e.nodeForRoute(placement.NodeID), accountID, runID, vols); err == nil {
			err = preparer.PrepareAppVolumes(waitCtx, e.nodeForRoute(placement.NodeID), accountID, versions)
		}
		cancel()
		switch {
		case err == nil:
			e.jobVolumePins.set(runID, "")
			return placement, nil
		case errors.Is(err, errAppVolumesUnsupported), errors.Is(err, errAppVolumesNoRoom):
			refused = err
			req.PendingLayerNodeID = ""
			req.ExcludeNodeIDs = append(req.ExcludeNodeIDs, placement.NodeID)
		case ctx.Err() != nil:
			return Placement{}, ctx.Err()
		default:
			e.jobVolumePins.set(runID, placement.NodeID)
			return Placement{}, fmt.Errorf("%w: node %s: %w", errJobVolumesPreparing, placement.NodeID, err)
		}
	}
}

// jobVolumeRoom asks the node whether the copy the job writes fits its volume
// disk. It answers errAppVolumesNoRoom when not; a node that cannot say counts
// as having room, as for a session (ADR-20261231023000 §1), and its boot then
// refuses the job.
func (e *Engine) jobVolumeRoom(ctx context.Context, nodeID, accountID, runID string, vols []JobVmmVolume) error {
	router, ok := e.vmm.(sandboxVolumeRoomRouter)
	if !ok {
		return nil
	}
	gb := 0
	for _, v := range vols {
		if v.Write {
			gb += v.SizeGB
		}
	}
	if gb == 0 {
		return nil
	}
	room, err := router.SandboxVolumeRoom(ctx, nodeID, &vmmdpb.SandboxVolumeRoomRequest{
		AccountId: accountID, SandboxId: runID, VolumeGb: int32(gb)}) //nolint:gosec // G115: bounded volume size.
	if err == nil && !room.GetFits() {
		return errAppVolumesNoRoom
	}
	return nil
}

// nodeVolumeDiskFull reports vmmd's refusal of volumes its node has no disk
// for. A sender that predates grpcerr's title field puts both in the title.
func nodeVolumeDiskFull(err error) bool {
	var problem *api.Problem
	return errors.As(err, &problem) && strings.HasPrefix(problem.Title, api.NodeVolumeDiskFullTitle)
}

// deferFullNodeJob puts a task back in the queue whose node filled up between
// the question for room and the boot. It spends none of the job's retries,
// and the next try goes to another node.
func (e *Engine) deferFullNodeJob(ctx context.Context, runID string, taskIndex int, instanceID, nodeID string, tok LeaseToken) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DestroyTimeout)
	defer cancel()
	if e.vmm != nil {
		if err := e.vmm.Destroy(ctx, e.nodeForRoute(nodeID), instanceID); err != nil {
			return err
		}
	}
	if err := e.store.JobTaskRequeue(ctx, runID, taskIndex, e.clockNow().Add(jobVolumeNoNodeDefer)); err != nil {
		return err
	}
	e.settleJobInstance(ctx, instanceID, "volume_disk_full")
	if e.jobLeaser != nil {
		if err := e.jobLeaser.Release(ctx, tok, e.ownerNodeID); err != nil && !errors.Is(err, ErrLeaseNotFound) {
			e.log.Warn("sched: release the lease of a job its node had no room for", "run", runID, "task", taskIndex, "err", err)
		}
	}
	e.jobVolumeFullNodes.set(runID, nodeID)
	return nil
}

// jobVolumeDefer is how long a task that could not start for its volumes
// waits; 0 for any other cause.
func jobVolumeDefer(err error) time.Duration {
	switch {
	case errors.Is(err, errJobVolumesPreparing):
		return jobVolumePreparingDefer
	case errors.Is(err, errJobVolumeBusy):
		return jobVolumeBusyDefer
	case errors.Is(err, errJobVolumesNotPlaced):
		return jobVolumeNoNodeDefer
	}
	return 0
}

// jobRunWrites reports whether the run writes a volume.
func (e *Engine) jobRunWrites(ctx context.Context, runID string) (bool, error) {
	if e.jobVolumes == nil {
		return false, nil
	}
	vols, err := e.jobVolumes.JobRunVolumes(ctx, runID)
	if err != nil {
		return false, fmt.Errorf("sched: volumes of job run %s: %w", runID, err)
	}
	for _, v := range vols {
		if v.Writes() {
			return true, nil
		}
	}
	return false, nil
}

// publishJobVolume stops the VM of an attempt that succeeded and makes what
// it wrote the volume's newest version. It keeps trying for
// api.JobVolumePublishMax. errJobVolumeAttemptEnded: the task is not the
// attempt's any more.
func (e *Engine) publishJobVolume(ctx context.Context, a agentstore.JobAttempt, nodeID string, output json.RawMessage) error {
	vmm, ok := e.jobVmmClient.(jobVolumeVMM)
	if !ok {
		return errJobVolumeLost
	}
	const lease = api.JobVolumePublishMax + jobVolumeLeaseSlack
	pub, err := e.jobVolumes.BeginJobVolumePublish(ctx, a, output, lease)
	if errors.Is(err, agentstore.ErrNotFound) {
		return errJobVolumeAttemptEnded
	}
	if err != nil {
		return err
	}
	instance, err := uuid.Parse(a.InstanceID)
	if err != nil {
		return fmt.Errorf("%w: instance %q", errJobVolumeLost, a.InstanceID)
	}
	spec := JobVolumePublishSpec{NodeID: e.nodeForRoute(nodeID), InstanceID: a.InstanceID, AccountID: pub.AccountID, VolumeID: pub.VolumeID,
		// The same for every try, so a second one finds what the first stored.
		VersionID: uuid.NewSHA1(instance, []byte(pub.VolumeID)).String()}
	ctx, cancel := context.WithTimeout(ctx, api.JobVolumePublishMax)
	defer cancel()
	for try := 1; ; try++ {
		e.stopJobInstance(ctx, a.InstanceID, nodeID, "job_exit")
		// vmmd's last heartbeat may have shortened the lease.
		if _, err = e.jobVolumes.BeginJobVolumePublish(ctx, a, nil, lease); errors.Is(err, agentstore.ErrNotFound) {
			return errJobVolumeAttemptEnded
		}
		if err == nil {
			err = e.tryPublishJobVolume(ctx, vmm, a, spec)
		}
		if err == nil || errors.Is(err, errJobVolumeAttemptEnded) || errors.Is(err, errJobVolumeLost) {
			return err
		}
		e.log.Warn("sched: job volume not stored yet", "run", a.RunID, "instance", a.InstanceID, "volume_id", spec.VolumeID, "try", try, "err", err)
		select {
		case <-ctx.Done():
			return fmt.Errorf("sched: store job volume: %w", err)
		case <-time.After(jobVolumePublishRetry):
		}
	}
}

func (e *Engine) tryPublishJobVolume(ctx context.Context, vmm jobVolumeVMM, a agentstore.JobAttempt, spec JobVolumePublishSpec) error {
	version, err := vmm.PublishJobVolume(ctx, spec)
	if err != nil {
		return err
	}
	version.VersionID, version.NodeID = spec.VersionID, spec.NodeID
	held, err := e.jobVolumes.RecordJobVolumeVersion(ctx, a, version)
	if err == nil && !held {
		return errJobVolumeAttemptEnded
	}
	return err
}

// dropJobVolume deletes what an attempt that did not succeed wrote. vmmd
// deletes a copy this misses later.
func (e *Engine) dropJobVolume(ctx context.Context, nodeID, accountID, instanceID string) {
	vmm, ok := e.jobVmmClient.(jobVolumeVMM)
	if !ok || instanceID == "" {
		return
	}
	dropCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DestroyTimeout)
	defer cancel()
	if err := vmm.DropJobVolume(dropCtx, e.nodeForRoute(nodeID), accountID, instanceID); err != nil {
		e.log.Warn("sched: drop job volume copy", "instance", instanceID, "node", nodeID, "err", err)
	}
}

// abandonJobVolume drops what an ended attempt of runID wrote, which nobody
// will publish, so its disk does not wait for vmmd's sweep. Call it once the
// attempt's VM has stopped.
func (e *Engine) abandonJobVolume(ctx context.Context, runID, nodeID, instanceID string) {
	if e.jobVolumes == nil || instanceID == "" {
		return
	}
	writes, err := e.jobRunWrites(ctx, runID)
	if err == nil && !writes {
		return
	}
	run, runErr := e.store.JobRunGetByID(ctx, runID)
	if err = errors.Join(err, runErr); err != nil {
		e.log.Warn("sched: job volume copy left for the node's sweep", "instance", instanceID, "node", nodeID, "err", err)
		return
	}
	e.dropJobVolume(ctx, nodeID, run.AccountID, instanceID)
}

// stopJobInstance is cleanupJobInstance for an instance that may have
// stopped already.
func (e *Engine) stopJobInstance(ctx context.Context, instanceID, nodeID, reason string) {
	if ins, err := e.store.InstanceByID(ctx, instanceID); err == nil && ins.State == string(state.StateStopped) {
		return
	}
	e.cleanupJobInstance(ctx, instanceID, nodeID, reason)
}

// ResumeJobVolumePublishes goes on with the attempts a scheduler that stopped
// was storing the volumes of. Their VMs may be gone, so nothing else would
// settle them.
func (e *Engine) ResumeJobVolumePublishes(ctx context.Context, limit int) (int, error) {
	if e.jobVolumes == nil {
		return 0, nil
	}
	attempts, err := e.jobVolumes.PublishingJobAttempts(ctx, limit)
	if err != nil {
		return 0, fmt.Errorf("sched: resume job volumes: %w", err)
	}
	lifecycleCtx := e.jobContext //nolint:contextcheck // the engine's lifecycle owns the publication, not this tick.
	if lifecycleCtx == nil {
		lifecycleCtx = context.WithoutCancel(ctx)
	}
	resumed := 0
	for _, a := range attempts {
		key := jobExitWatchKey(a.RunID, a.TaskIndex, a.LeaseToken)
		if _, loaded := e.jobExitWatches.LoadOrStore(key, struct{}{}); loaded {
			continue
		}
		resumed++
		go func() {
			defer e.jobExitWatches.Delete(key)
			pub, err := e.jobVolumes.BeginJobVolumePublish(lifecycleCtx, a.JobAttempt, nil, api.JobVolumePublishMax)
			if err == nil {
				err = e.HandleJobExit(context.WithoutCancel(lifecycleCtx), a.AccountID, a.RunID, a.TaskIndex, 0, "succeeded", a.LeaseToken, pub.OutputManifest)
			}
			if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, ErrLeaseHeldByOther) {
				e.log.Warn("sched: resume job volume", "run", a.RunID, "task", a.TaskIndex, "err", err)
			}
		}()
	}
	return resumed, nil
}

func jobVolumesToProto(vols []JobVmmVolume) []*vmmdpb.JobVolume {
	if len(vols) == 0 {
		return nil
	}
	out := make([]*vmmdpb.JobVolume, len(vols))
	for i, v := range vols {
		out[i] = &vmmdpb.JobVolume{VolumeId: v.VolumeID, VersionId: v.VersionID, MountPath: v.MountPath, Write: v.Write,
			SizeGb: int32(v.SizeGB)} //nolint:gosec // G115: a volume's size in GB.
	}
	return out
}

// PublishJobVolume stores what a stopped job wrote as a version.
func (c *VMMClient) PublishJobVolume(ctx context.Context, spec JobVolumePublishSpec) (agentstore.JobVolumeVersion, error) {
	resp, err := c.cli.PublishJobVolume(ctx, &vmmdpb.PublishJobVolumeRequest{Instance: spec.InstanceID, AccountId: spec.AccountID,
		VolumeId: spec.VolumeID, VersionId: spec.VersionID})
	switch status.Code(err) {
	case codes.OK:
		return agentstore.JobVolumeVersion{VersionID: spec.VersionID, NodeID: spec.NodeID, SizeBytes: resp.GetSizeBytes(),
			DataChunks: int(resp.GetDataChunks()), UploadedBytes: resp.GetUploadedBytes()}, nil
	case codes.NotFound, codes.Unimplemented:
		return agentstore.JobVolumeVersion{}, errJobVolumeLost
	}
	return agentstore.JobVolumeVersion{}, liftErr(err)
}

// DropJobVolume deletes what a stopped job wrote.
func (c *VMMClient) DropJobVolume(ctx context.Context, _, accountID, instanceID string) error {
	_, err := c.cli.DropJobVolume(ctx, &vmmdpb.DropJobVolumeRequest{AccountId: accountID, Instance: instanceID})
	if err != nil {
		return liftErr(err)
	}
	return nil
}

func (r *VMMRouter) jobVolumeVMM(ctx context.Context, nodeID string) (jobVolumeVMM, error) {
	cli, err := r.resolveFor(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	vmm, ok := cli.(jobVolumeVMM)
	if !ok {
		return nil, errJobVolumeLost
	}
	return vmm, nil
}

// PublishJobVolume stores what a stopped job on spec.NodeID wrote.
func (r *VMMRouter) PublishJobVolume(ctx context.Context, spec JobVolumePublishSpec) (agentstore.JobVolumeVersion, error) {
	vmm, err := r.jobVolumeVMM(ctx, spec.NodeID)
	if err != nil {
		return agentstore.JobVolumeVersion{}, err
	}
	return vmm.PublishJobVolume(ctx, spec)
}

// DropJobVolume deletes what a stopped job on nodeID wrote.
func (r *VMMRouter) DropJobVolume(ctx context.Context, nodeID, accountID, instanceID string) error {
	vmm, err := r.jobVolumeVMM(ctx, nodeID)
	if err != nil {
		return err
	}
	return vmm.DropJobVolume(ctx, nodeID, accountID, instanceID)
}

// jobVolumeNotStored is the message of a task whose command succeeded but
// whose volume was not stored.
func jobVolumeNotStored(err error) string {
	msg := api.CodeVolumePublishFailed + ": the command succeeded, but the volume it wrote was not stored; the volume keeps its last version"
	if errors.Is(err, errJobVolumeLost) {
		msg += " (the node lost the copy)"
	}
	return msg
}
