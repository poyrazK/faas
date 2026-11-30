package gateway

import (
	"context"
	"errors"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"google.golang.org/grpc"
)

// Gateway forwarding never saves sandbox browser profiles (ADR-20261128180713;
// pkg/gateway/sandboxdata owns that call). Keep these test clients explicit,
// as the rehearsal restore stubs are, so an unexpected call fails.
func (*stubVmmdClient) SaveSandboxBrowserProfile(context.Context, *vmmdpb.SaveSandboxBrowserProfileRequest, ...grpc.CallOption) (*vmmdpb.SaveSandboxBrowserProfileResponse, error) {
	return nil, errors.New("unexpected browser profile save in forwarding client")
}

func (*activityPanicClient) SaveSandboxBrowserProfile(context.Context, *vmmdpb.SaveSandboxBrowserProfileRequest, ...grpc.CallOption) (*vmmdpb.SaveSandboxBrowserProfileResponse, error) {
	return nil, errors.New("unexpected browser profile save in activity client")
}

func (*upgradeWireClient) SaveSandboxBrowserProfile(context.Context, *vmmdpb.SaveSandboxBrowserProfileRequest, ...grpc.CallOption) (*vmmdpb.SaveSandboxBrowserProfileResponse, error) {
	return nil, errors.New("unexpected browser profile save in upgrade client")
}
