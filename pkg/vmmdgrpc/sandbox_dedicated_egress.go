package vmmdgrpc

import (
	"context"
	"net/http"
	"net/netip"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"google.golang.org/grpc/codes"
)

// WithDedicatedEgressCheck installs the inventory check for dedicated
// sandbox egress addresses (ADR-20261220090000 §5): check answers nil only
// when ip is accountID's dedicated address on this node.
func (s *Server) WithDedicatedEgressCheck(check func(ctx context.Context, accountID string, ip netip.Addr) error) *Server {
	s.dedicatedEgressCheck = check
	return s
}

// sandboxDedicatedEgress validates a start frame's dedicated egress address
// and sets it on wake. vmmd is root and routes the address, so it trusts
// only its own inventory read, never the frame alone.
func (s *Server) sandboxDedicatedEgress(ctx context.Context, start *vmmdpb.RunSandboxStart, wake *fcvm.SandboxWakeRequest) *api.Problem {
	raw := start.GetDedicatedEgressIp()
	if raw == "" {
		return nil
	}
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(int(codes.InvalidArgument), api.CodeValidation, "Invalid sandbox session", detail)
	}
	ip, err := netip.ParseAddr(raw)
	if err != nil || !ip.Is4() {
		return invalid("dedicated_egress_ip must be an IPv4 address")
	}
	if err := api.ValidateStaticEgressIP(ip); err != nil {
		return invalid("dedicated_egress_ip: " + err.Error())
	}
	if wake.Network != api.SandboxNetworkWeb && wake.Network != api.SandboxNetworkRegistries {
		return invalid("dedicated_egress_ip needs network_mode web or registries")
	}
	if wake.EgressProxyID != "" || len(wake.EgressProxySealed) > 0 {
		return invalid("dedicated_egress_ip and an egress proxy exclude each other")
	}
	unavailable := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "Dedicated egress unavailable", detail)
	}
	if s.dedicatedEgressCheck == nil {
		return unavailable("this node has no dedicated egress inventory")
	}
	if err := s.dedicatedEgressCheck(ctx, wake.AccountID, ip); err != nil {
		return unavailable(err.Error())
	}
	wake.DedicatedEgress = ip
	return nil
}
