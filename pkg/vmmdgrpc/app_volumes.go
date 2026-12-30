package vmmdgrpc

// adr: 20261228093500 §3 — the volume versions an app's VM reads.

import (
	"context"
	"errors"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// appVolumeVMM is a VMM whose apps read volumes.
type appVolumeVMM interface {
	SupportsAppVolumes() bool
	PrepareReadVolumes(ctx context.Context, accountID string, vols []fcvm.ReadVolume) error
}

func (s *Server) appVolumes() (appVolumeVMM, bool) {
	v, ok := s.vmm.(appVolumeVMM)
	return v, ok && v.SupportsAppVolumes()
}

func readVolumesFromProto(in []*vmmdpb.AppVolume) []fcvm.ReadVolume {
	if len(in) == 0 {
		return nil
	}
	out := make([]fcvm.ReadVolume, len(in))
	for i, v := range in {
		out[i] = fcvm.ReadVolume{VolumeID: v.GetVolumeId(), VersionID: v.GetVersionId(), MountPath: v.GetMountPath()}
	}
	return out
}

// PrepareAppVolumes makes volume versions files on this node.
func (s *Server) PrepareAppVolumes(ctx context.Context, req *vmmdpb.PrepareAppVolumesRequest) (_ *vmmdpb.PrepareAppVolumesResponse, err error) {
	started := time.Now()
	defer func() { s.ops.Observe("PrepareAppVolumes", time.Since(started), err) }()
	vmm, ok := s.appVolumes()
	if !ok {
		return nil, status.Error(codes.Unimplemented, "this vmmd boots no app with volumes")
	}
	err = vmm.PrepareReadVolumes(ctx, req.GetAccountId(), readVolumesFromProto(req.GetVolumes()))
	switch {
	case err == nil:
		return &vmmdpb.PrepareAppVolumesResponse{}, nil
	case ctx.Err() != nil:
		return nil, status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, fcvm.ErrVolumeReadCacheFull):
		return nil, status.Error(codes.ResourceExhausted, err.Error())
	}
	s.log.Warn("vmmd: app volumes not prepared", "account_id", req.GetAccountId(), "err", err)
	return nil, status.Error(codes.Unavailable, "a volume version could not be prepared")
}
