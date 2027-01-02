//go:build !metal

package netns

import "context"

// ListSandboxTrafficInNetns is the non-metal stub.
func ListSandboxTrafficInNetns(context.Context, string) ([]SandboxTrafficFlow, error) {
	return nil, nil
}

// ReadSandboxUploadInNetns is the non-metal stub: no table.
func ReadSandboxUploadInNetns(context.Context, string) (SandboxUpload, bool, error) {
	return SandboxUpload{}, false, nil
}

// ListEgressFlowsInNetns is the non-metal stub: no namespaces, no flows.
func ListEgressFlowsInNetns(context.Context, string) ([]EgressFlow, error) {
	return nil, nil
}

// ListEgressDropsInNetns is the non-metal stub: no namespaces, no drops.
func ListEgressDropsInNetns(context.Context, string) ([]EgressFlow, error) {
	return nil, nil
}

// ListEgressUDPFlowsInNetns is the non-metal stub.
func ListEgressUDPFlowsInNetns(context.Context, string) ([]EgressFlow, error) {
	return nil, nil
}
