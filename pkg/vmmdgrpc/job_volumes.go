package vmmdgrpc

// adr: 20261228093500 §4 — the volumes jobs attach, and what they wrote.

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// jobVolumeVMM is a VMM whose jobs write volumes.
type jobVolumeVMM interface {
	PublishJobVolume(ctx context.Context, p fcvm.JobVolumePublish) (fcvm.SandboxVolumeBackup, error)
	DropJobVolume(accountID, instance string) error
}

func jobVolumesFromProto(in []*vmmdpb.JobVolume) []fcvm.JobVolume {
	if len(in) == 0 {
		return nil
	}
	out := make([]fcvm.JobVolume, len(in))
	for i, v := range in {
		out[i] = fcvm.JobVolume{VolumeID: v.GetVolumeId(), VersionID: v.GetVersionId(), MountPath: v.GetMountPath(),
			Write: v.GetWrite(), SizeGB: int(v.GetSizeGb())}
	}
	return out
}

// PublishJobVolume stores a finished job's volume copy as a version.
func (s *Server) PublishJobVolume(ctx context.Context, req *vmmdpb.PublishJobVolumeRequest) (_ *vmmdpb.PublishJobVolumeResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("PublishJobVolume", time.Since(started), err) }()
	vmm, ok := s.vmm.(jobVolumeVMM)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "this vmmd keeps no volumes for jobs")
	}
	b, err := vmm.PublishJobVolume(ctx, fcvm.JobVolumePublish{Instance: req.GetInstance(), AccountID: req.GetAccountId(),
		VolumeID: req.GetVolumeId(), VersionID: req.GetVersionId()})
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("vmmd: job volume not published", "instance", req.GetInstance(), "volume_id", req.GetVolumeId(), "err", err)
		}
		return nil, jobVolumeStatus(ctx, err, "the job's volume could not be stored")
	}
	s.log.Info("vmmd: job volume published", "instance", req.GetInstance(), "volume_id", req.GetVolumeId(),
		"version_id", req.GetVersionId(), "uploaded_bytes", b.Stats.BytesUploaded, "ms", time.Since(started).Milliseconds())
	return &vmmdpb.PublishJobVolumeResponse{SizeBytes: b.Manifest.SizeBytes, UploadedBytes: b.Stats.BytesUploaded,
		DataChunks: int32(len(b.Manifest.ChunkSet()))}, nil //nolint:gosec // G115: chunk count of a volume ≤ 1 TB.
}

// DropJobVolume deletes a finished job's volume copy.
func (s *Server) DropJobVolume(ctx context.Context, req *vmmdpb.DropJobVolumeRequest) (*vmmdpb.DropJobVolumeResponse, error) {
	vmm, ok := s.vmm.(jobVolumeVMM)
	if !ok {
		return nil, status.Error(codes.Unimplemented, "this vmmd keeps no volumes for jobs")
	}
	if err := vmm.DropJobVolume(req.GetAccountId(), req.GetInstance()); err != nil {
		return nil, jobVolumeStatus(ctx, err, "the job's volume copy could not be deleted")
	}
	return &vmmdpb.DropJobVolumeResponse{}, nil
}

func jobVolumeStatus(ctx context.Context, err error, message string) error {
	switch {
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, fcvm.ErrJobVolumeGone):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, fcvm.ErrJobVolumeInUse):
		return status.Error(codes.FailedPrecondition, err.Error())
	}
	return status.Error(codes.Unavailable, message)
}
