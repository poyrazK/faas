package vmmdgrpc

// adr: 20261231023000 — vmmd removes idle volume copies the node has no room
// for, brings one back as it was when its session returns, and tells schedd
// whether a session's volumes fit here.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/volbackup"
)

// sandboxVolumeReclaimEvery is how often idle volume copies are looked at.
const sandboxVolumeReclaimEvery = time.Minute

// SandboxVolumeRoom reports whether a session's volumes fit this node now.
func (s *Server) SandboxVolumeRoom(_ context.Context, req *vmmdpb.SandboxVolumeRoomRequest) (*vmmdpb.SandboxVolumeRoomResponse, error) {
	if s.sandboxVolumes == nil {
		return nil, status.Error(codes.Unimplemented, "this vmmd keeps no sandbox volumes")
	}
	if uuid.Validate(req.GetAccountId()) != nil || uuid.Validate(req.GetSandboxId()) != nil || req.GetVolumeGb() < 0 ||
		req.GetVolumeGb() > fcvm.SandboxVolumeMaxGB || len(req.GetNamedVolumes()) > fcvm.SandboxNamedVolumesMax {
		return nil, status.Error(codes.InvalidArgument, "not a session's volumes")
	}
	if id := req.GetVolumeBackupId(); id != "" && uuid.Validate(id) != nil {
		return nil, status.Error(codes.InvalidArgument, "volume_backup_id must be a UUID")
	}
	err := s.sandboxVolumes.Fits(sessionVolumeClaims(req.GetAccountId(), req.GetSandboxId(), int(req.GetVolumeGb()), req.GetNamedVolumes()))
	if err != nil && !errors.Is(err, fcvm.ErrSandboxVolumeDiskFull) {
		return nil, status.Error(codes.Unavailable, "the node's volume disk could not be read")
	}
	if err == nil {
		return &vmmdpb.SandboxVolumeRoomResponse{Fits: true}, nil
	}
	return &vmmdpb.SandboxVolumeRoomResponse{VolumeStored: req.GetVolumeGb() == 0 ||
		!s.sandboxVolumes.HoldsOnly(req.GetAccountId(), req.GetSandboxId(), req.GetVolumeBackupId())}, nil
}

// restoreEvicted brings an evicted copy back when it was newer than backupID,
// the newest backup its owner has on record: with the copy still here, the
// session would have continued from it (prepareVolumeFile).
func (s *Server) restoreEvicted(ctx context.Context, accountID, id, backupID string) (bool, error) {
	last, ok := s.sandboxVolumes.Evicted(accountID, id)
	if !ok || last.ID == backupID || s.sandboxStorage == nil {
		return false, nil
	}
	if backupID != "" {
		want, err := volbackup.ReadManifest(ctx, s.sandboxStorage, accountID, id, backupID)
		if err != nil {
			return false, err
		}
		if last.CreatedAt.Before(want.CreatedAt) {
			return false, nil
		}
	}
	started := time.Now()
	_, err := s.sandboxVolumes.RestoreBackupFrom(ctx, s.sandboxStorage, accountID, id, id, last.ID)
	if errors.Is(err, storage.ErrNotFound) || errors.Is(err, volbackup.ErrUnreadable) {
		s.log.Warn("sandbox: an evicted volume's backup is gone; using the recorded one", "volume", id, "evicted_backup_id", last.ID, "backup_id", backupID)
		return false, nil
	}
	s.ops.Observe("SandboxVolumeRestore", time.Since(started), err)
	return err == nil, err
}

// RunSandboxVolumeReclaim removes idle volume copies the node has no room for
// until ctx ends. Start it after AdoptSandboxes.
func (s *Server) RunSandboxVolumeReclaim(ctx context.Context) {
	if s.sandboxVolumes == nil || s.sandboxStorage == nil {
		return
	}
	idle := prometheus.NewGauge(prometheus.GaugeOpts{Name: "vmmd_sandbox_volume_idle_bytes",
		Help: "Disk the volume copies no live sandbox session uses take on this node."})
	evicted := prometheus.NewCounter(prometheus.CounterOpts{Name: "vmmd_sandbox_volume_evictions_total",
		Help: "Idle sandbox volume copies removed from this node because their disk was needed; the store holds each one's backup."})
	kept := prometheus.NewGauge(prometheus.GaugeOpts{Name: "vmmd_sandbox_volume_idle_kept",
		Help: "Idle sandbox volume copies whose disk is needed but that stay, because no stored backup is known to hold everything in them."})
	if reg := s.ops.Registry(); reg != nil {
		reg.MustRegister(idle, evicted, kept)
	}
	tick := time.NewTicker(sandboxVolumeReclaimEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		got, err := s.sandboxVolumes.ReclaimIdle(ctx, s.sandboxStorage)
		if err != nil {
			s.log.Warn("sandbox: reclaim idle volumes", "err", err)
		}
		idle.Set(float64(got.Bytes))
		evicted.Add(float64(got.Evicted))
		kept.Set(float64(got.Kept))
		if got.Evicted > 0 {
			s.log.Info("sandbox: removed idle volume copies", "copies", got.Evicted, "bytes", got.EvictedBytes, "idle_bytes", got.Bytes, "kept", got.Kept)
		}
	}
}
