package gateway

// Named volume RPCs (ADR-20261228093500) are called by schedd, never by the
// forward proxy; the gateway's vmmd fakes refuse them.

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
)

func (*stubVmmdClient) PrepareAppVolumes(context.Context, *vmmdpb.PrepareAppVolumesRequest, ...grpc.CallOption) (*vmmdpb.PrepareAppVolumesResponse, error) {
	return nil, status.Error(codes.Unimplemented, "PrepareAppVolumes is not served by the gateway")
}

func (*stubVmmdClient) PublishJobVolume(context.Context, *vmmdpb.PublishJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.PublishJobVolumeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "PublishJobVolume is not served by the gateway")
}

func (*stubVmmdClient) DropJobVolume(context.Context, *vmmdpb.DropJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.DropJobVolumeResponse, error) {
	return nil, status.Error(codes.Unimplemented, "DropJobVolume is not served by the gateway")
}
