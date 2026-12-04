package fcvm

// Customer egress proxies (ADR-20261202083459 §1). apid seals a proxy's URL
// to the fleet recipient, bound to the proxy's id; vmmd opens it here with
// the fleet identity and gives it to the agent egress gateway's proxy with
// the VM's registration. The URL never enters the guest, and a session that
// names a proxy never leaves from Gregale's own addresses instead.

import (
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretbox"
)

// ErrEgressProxyUnavailable refuses a session with a customer egress proxy
// on a node that cannot carry it: no agent egress gateway, or no fleet
// identity to open the proxy with.
var ErrEgressProxyUnavailable = errors.New("egress_proxy_unavailable: this node cannot send a session through a customer egress proxy")

// EgressProxyNamespace binds a sealed proxy URL to its proxy.
func EgressProxyNamespace(proxyID string) string { return api.SandboxEgressProxyNamespace(proxyID) }

// EgressProxyURLMaxBytes bounds a sealed proxy URL's plaintext.
const EgressProxyURLMaxBytes = 2048

// sandboxEgressProxy opens a session's sealed proxy URL. A session without
// one answers "".
func (m *Manager) sandboxEgressProxy(req SandboxWakeRequest) (string, error) {
	if len(req.EgressProxySealed) == 0 {
		if req.EgressProxyID != "" {
			// A deleted proxy, or a caller that lost its URL: never leave
			// from Gregale's addresses in its place.
			return "", ErrEgressProxyUnavailable
		}
		return "", nil
	}
	if req.Network != api.SandboxNetworkWeb || req.EgressProxyID == "" {
		return "", errors.New("fcvm: only a web session goes through an egress proxy")
	}
	if !m.agentEgressOn() || len(m.hostIdentities) == 0 {
		return "", ErrEgressProxyUnavailable
	}
	namespace, plain, err := secretbox.OpenBytesMulti(m.hostIdentities, req.EgressProxySealed)
	if err != nil {
		return "", fmt.Errorf("%w: open the proxy: %w", ErrEgressProxyUnavailable, err)
	}
	if namespace != EgressProxyNamespace(req.EgressProxyID) || len(plain) == 0 || len(plain) > EgressProxyURLMaxBytes {
		return "", fmt.Errorf("%w: the sealed proxy is not this session's", ErrEgressProxyUnavailable)
	}
	return string(plain), nil
}
