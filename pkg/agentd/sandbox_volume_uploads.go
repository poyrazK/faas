package agentd

// adr: 20261228053000 §3 — files uploaded to named volumes. A replica claims
// a volume's waiting uploads and has schedd's choice of node write them into
// one new version; no session writes the volume meanwhile. A lost node's
// claim runs out and the uploads are claimed again.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

const (
	// volumeUploadTick is how often uploads are looked for without a
	// notification.
	volumeUploadTick = 5 * time.Second
	// volumeUploadWriters is how many volumes a replica has written at once,
	// each of another account (SandboxVolumeUploadWritersPerAccount).
	volumeUploadWriters = 4
	// volumeUploadFailed is what an upload says once every try failed.
	volumeUploadFailed = "the volume could not be written; try the change again"
)

// volumeUploadTimeout leaves a node's answer time to be recorded before the
// claim runs out.
func volumeUploadTimeout() time.Duration {
	return time.Duration(api.SandboxVolumeUploadLeaseSec)*time.Second - 30*time.Second
}

// writeVolumeUploads writes uploads as they are received, until ctx ends.
func (s *Sandboxes) writeVolumeUploads(ctx context.Context) {
	if s.scfg.Workspaces == nil {
		return
	}
	// The tick finds uploads whose notification was lost or whose wait ran
	// out.
	tick := time.NewTicker(volumeUploadTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.uploads:
		}
		for ctx.Err() == nil {
			wrote, err := s.writeVolumeUploadsOnce(ctx)
			if err != nil && ctx.Err() == nil {
				s.log.Warn("agentd: write volume uploads", "err", err)
			}
			if !wrote || err != nil {
				break
			}
		}
	}
}

// writeVolumeUploadsOnce writes one volume's uploads and reports whether any
// waited.
func (s *Sandboxes) writeVolumeUploadsOnce(ctx context.Context) (bool, error) {
	job, ok, err := s.store.ClaimSandboxVolumeUploads(ctx)
	if err != nil || !ok {
		return false, err
	}
	req := &scheddpb.WriteSandboxVolumeFilesRequest{PreferredNodeId: job.NodeID, AccountId: job.AccountID, VolumeId: job.VolumeID,
		BaseVersionId: job.BaseVersionID, VersionId: job.VersionID, SizeGb: int32(job.SizeGB)} //nolint:gosec // G115: bounded volume size.
	for _, u := range job.Uploads {
		req.Files = append(req.Files, &scheddpb.SandboxVolumeFile{UploadId: u.ID, Path: u.Path, Mode: u.Mode, SizeBytes: u.SizeBytes, Sha256: u.SHA256,
			Operation: u.Operation, ToPath: u.ToPath, Recursive: u.Recursive})
	}
	started := s.now()
	wctx, cancel := context.WithTimeout(ctx, volumeUploadTimeout())
	var resp *scheddpb.WriteSandboxVolumeFilesResponse
	if err = s.placeVolumeUploads(wctx, job, req); err == nil {
		resp, err = s.schedd.WriteSandboxVolumeFiles(wctx, req)
	}
	cancel()
	// Recorded even as the replica stops: the version is stored.
	ctx = context.WithoutCancel(ctx)
	if err != nil {
		err = fmt.Errorf("volume %s: %w", job.VolumeID, err)
		return true, errors.Join(err, s.retryVolumeUploads(ctx, job))
	}
	r := agentstore.SandboxVolumeUploadResult{VersionID: req.GetVersionId(), NodeID: resp.GetNodeId(), SizeBytes: resp.GetSizeBytes(),
		DataChunks: int(resp.GetDataChunks()), UploadedBytes: resp.GetUploadedBytes(), Failed: map[string]string{}}
	for _, f := range resp.GetFailures() {
		r.Failed[f.GetUploadId()] = f.GetMessage()
	}
	if !resp.GetStored() && len(r.Failed) < len(job.Uploads) {
		return true, errors.Join(errors.New("a node stored no version and named no reason"),
			s.retryVolumeUploads(ctx, job))
	}
	done, err := s.store.FinishSandboxVolumeUploads(ctx, job, r)
	if err != nil {
		return true, err
	}
	s.log.Info("agentd: volume uploads written", "volume_id", job.VolumeID, "version_id", r.VersionID, "node_id", r.NodeID,
		"files", len(job.Uploads), "failed", len(r.Failed), "recorded", done, "ms", s.now().Sub(started).Milliseconds())
	if done {
		for _, u := range job.Uploads {
			s.deleteUploadBytes(ctx, job.AccountID, u.ID)
		}
	}
	return true, nil
}

// placeVolumeUploads records the nodes that may write the job before one is
// asked: secretd grants them the account's volumes while the claim lasts.
func (s *Sandboxes) placeVolumeUploads(ctx context.Context, job agentstore.SandboxVolumeUploadJob, req *scheddpb.WriteSandboxVolumeFilesRequest) error {
	placed, err := s.schedd.PlaceSandboxVolumeWrite(ctx, &scheddpb.PlaceSandboxVolumeWriteRequest{PreferredNodeId: job.NodeID})
	if status.Code(err) == codes.Unimplemented {
		return nil // an older schedd picks as it writes; its nodes need no grant
	}
	if err != nil {
		return fmt.Errorf("place volume write: %w", err)
	}
	req.NodeIds = placed.GetNodeIds()
	return s.store.PlaceSandboxVolumeUploads(ctx, job, req.GetNodeIds())
}

// retryVolumeUploads has the job tried again after 5 s, then 15 s and so on:
// a deploy or a node's restart outlasts a few seconds.
func (s *Sandboxes) retryVolumeUploads(ctx context.Context, job agentstore.SandboxVolumeUploadJob) error {
	wait := volumeUploadTick
	for range job.Uploads[0].Attempts - 1 {
		wait *= 3
	}
	return s.store.RetrySandboxVolumeUploads(ctx, job, min(wait, 5*time.Minute), volumeUploadFailed)
}

// deleteUploadBytes deletes an upload's stored bytes; the sweep does it again
// before it forgets the upload.
func (s *Sandboxes) deleteUploadBytes(ctx context.Context, accountID, id string) bool {
	err := s.scfg.Workspaces.Delete(ctx, volbackup.UploadKey(accountID, id))
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		s.log.Warn("agentd: delete a volume upload's bytes", "upload_id", id, "err", err)
		return false
	}
	return true
}

// deleteUnrecordedVersions deletes the manifests of versions u was tried in
// that never became the volume's: a node stored one and its answer was lost,
// or the volume was deleted meanwhile. Left, it would keep its chunks.
func (s *Sandboxes) deleteUnrecordedVersions(ctx context.Context, u agentstore.SandboxVolumeUploadRef) bool {
	for _, id := range u.Unrecorded {
		err := s.scfg.Workspaces.Delete(ctx, volbackup.ManifestKey(u.AccountID, u.VolumeID, id))
		if err != nil && !storage.IsNotFound(err) {
			s.log.Warn("agentd: delete an unrecorded volume version", "volume_id", u.VolumeID, "version_id", id, "err", err)
			return false
		}
	}
	return true
}

// sweepVolumeUploads forgets finished, abandoned and deleted volumes'
// uploads.
func (s *Sandboxes) sweepVolumeUploads(ctx context.Context) error {
	old, err := s.store.ExpiredSandboxVolumeUploads(ctx, sandboxVolumeSweepBatch)
	if err != nil {
		return err
	}
	var errs []error
	for _, u := range old {
		if s.deleteUploadBytes(ctx, u.AccountID, u.ID) && s.deleteUnrecordedVersions(ctx, u) {
			errs = append(errs, s.store.PurgeSandboxVolumeUpload(ctx, u.ID))
		}
	}
	return errors.Join(errs...)
}
