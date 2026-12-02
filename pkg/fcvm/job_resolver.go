package fcvm

import "github.com/onebox-faas/faas/pkg/netns"

// jobServiceDiscoveryIP is the resolver a job guest's /etc/resolv.conf names:
// the node's tenant bridge, as bringUp stages for an app. A job's egress is
// DNS-gated like an app's, so without it the job could open no outbound
// connection (prod hunt r87). A qualification run keeps its pinned DNS.
func jobServiceDiscoveryIP(nc netns.Config, qualification bool) string {
	if qualification || !nc.HostBridgeIP.IsValid() {
		return ""
	}
	return nc.HostBridgeIP.String()
}
