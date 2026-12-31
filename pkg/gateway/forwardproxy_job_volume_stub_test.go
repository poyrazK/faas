package gateway

import (
	"context"

	"google.golang.org/grpc"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
)

func (*stubVmmdClient) PublishJobVolume(context.Context, *vmmdpb.PublishJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.PublishJobVolumeResponse, error) {
	return nil, nil
}

func (*stubVmmdClient) DropJobVolume(context.Context, *vmmdpb.DropJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.DropJobVolumeResponse, error) {
	return nil, nil
}

func (*fakeVmmdClient) PublishJobVolume(context.Context, *vmmdpb.PublishJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.PublishJobVolumeResponse, error) {
	return nil, nil
}

func (*fakeVmmdClient) DropJobVolume(context.Context, *vmmdpb.DropJobVolumeRequest, ...grpc.CallOption) (*vmmdpb.DropJobVolumeResponse, error) {
	return nil, nil
}
