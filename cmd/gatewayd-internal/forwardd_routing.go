package main

import (
	"crypto/tls"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/prometheus/client_golang/prometheus"
)

// WithForwardd turns forwardd routing on for the cache in mode (local or
// all; gateway.PreferForwardd); nodeName is the gateway's own compute node.
func (n *nodeCache) WithForwardd(mode string, store *state.PgStore, clientTLS *tls.Config, nodeName string, reg prometheus.Registerer) *nodeCache {
	if n == nil || store == nil {
		return n
	}
	if n.cache.PreferForwardd(mode, store.ComputeNodeByID, clientTLS, nodeName, reg) {
		n.log.Info("gateway: forwards prefer forwardd where nodes publish it", "mode", mode, "local_node", nodeName)
	}
	return n
}
