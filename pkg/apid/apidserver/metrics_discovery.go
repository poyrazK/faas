package apidserver

import (
	"net"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/daemonunitspec"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	computeMetricsDiscoveryPath   = "/v1/internal/metrics/targets"
	vmmdMetricsDiscoveryPath      = "/v1/internal/metrics/vmmd-targets"
	imagedMetricsDiscoveryPath    = "/v1/internal/metrics/imaged-targets"
	builderdMetricsDiscoveryPath  = "/v1/internal/metrics/builderd-targets"
	nodeMetricsDiscoveryPath      = "/v1/internal/metrics/node-targets"
	realtimedMetricsDiscoveryPath = "/v1/internal/metrics/realtimed-targets"
	promtailMetricsDiscoveryPath  = "/v1/internal/metrics/promtail-targets"
	scheddMetricsDiscoveryPath    = "/v1/internal/metrics/schedd-targets"
	// ADR-1343 §5: the app edge on each compute node, when the cell runs it.
	gatewaydPublicEdgeMetricsDiscoveryPath = "/v1/internal/metrics/gatewayd-public-edge-targets"
	cloudflaredMetricsDiscoveryPath        = "/v1/internal/metrics/cloudflared-targets"
	// ADR-20261031122757 §2: the S3 gateway on each compute node, when the
	// cell runs it, and its s3 tunnel connector.
	s3GatewayComputeMetricsDiscoveryPath = "/v1/internal/metrics/s3-gatewayd-compute-targets"
	cloudflaredS3MetricsDiscoveryPath    = "/v1/internal/metrics/cloudflared-s3-targets"
	// ADR-20261117185346 N6: agentproxyd in each compute node's
	// faas-agentgw namespace, through the node's metrics relay.
	agentproxydNodeMetricsDiscoveryPath = "/v1/internal/metrics/agentproxyd-node-targets"
	// connection-survival ADR: forwardd on nodes with its overlay listener.
	forwarddMetricsDiscoveryPath = "/v1/internal/metrics/forwardd-targets"
	maxMetricsDiscoveryTargets   = 1000
)

// metricsDiscoveryHandler is mounted only on apid's loopback metrics server.
// Keeping these paths out of handler() makes the isolation independent of
// reverse-proxy path filters and trusted forwarding headers.
func (s *server) metricsDiscoveryHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+computeMetricsDiscoveryPath, s.computeMetricsDiscovery)
	mux.HandleFunc("GET "+vmmdMetricsDiscoveryPath, s.vmmdMetricsDiscovery)
	mux.HandleFunc("GET "+imagedMetricsDiscoveryPath, s.imagedMetricsDiscovery)
	mux.HandleFunc("GET "+builderdMetricsDiscoveryPath, s.builderdMetricsDiscovery)
	mux.HandleFunc("GET "+nodeMetricsDiscoveryPath, s.nodeMetricsDiscovery)
	mux.HandleFunc("GET "+realtimedMetricsDiscoveryPath, s.realtimedMetricsDiscovery)
	mux.HandleFunc("GET "+promtailMetricsDiscoveryPath, s.promtailMetricsDiscovery)
	mux.HandleFunc("GET "+scheddMetricsDiscoveryPath, s.scheddMetricsDiscovery)
	mux.HandleFunc("GET "+gatewaydPublicEdgeMetricsDiscoveryPath, s.gatewaydPublicEdgeMetricsDiscovery)
	mux.HandleFunc("GET "+cloudflaredMetricsDiscoveryPath, s.cloudflaredMetricsDiscovery)
	mux.HandleFunc("GET "+s3GatewayComputeMetricsDiscoveryPath, s.s3GatewayComputeMetricsDiscovery)
	mux.HandleFunc("GET "+cloudflaredS3MetricsDiscoveryPath, s.cloudflaredS3MetricsDiscovery)
	mux.HandleFunc("GET "+agentproxydNodeMetricsDiscoveryPath, s.agentproxydNodeMetricsDiscovery)
	mux.HandleFunc("GET "+forwarddMetricsDiscoveryPath, s.forwarddMetricsDiscovery)
	return mux
}

// prometheusTargetGroup is the HTTP service-discovery wire shape described by
// Prometheus. One group is emitted per compute node so a node replacement
// replaces both its target and its bounded identity labels on the next
// refresh. Target URLs never become labels, which avoids leaking or creating
// high-cardinality endpoint data.
type prometheusTargetGroup struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

// computeMetricsDiscovery serves the control-plane Prometheus HTTP-SD
// endpoint. The source of truth is the active compute_nodes registry, not
// Ansible inventory. The endpoint is deliberately local-only: the public
// gateway proxy rejects the same path before its public /v1 forwarding rule,
// and the apid listener is loopback by default.
func (s *server) computeMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "gatewayd-internal", computeMetricsTarget)
}

func (s *server) vmmdMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "vmmd", daemonMetricsTarget("9104"))
}

func (s *server) imagedMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "imaged", daemonMetricsTarget("9102"))
}

func (s *server) builderdMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "builderd", daemonMetricsTarget("9105"))
}

func (s *server) nodeMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "node-compute", daemonMetricsTarget("9100"))
}

// realtimedMetricsDiscovery serves the managed realtime daemon's metrics
// from every active compute node. Realtime sockets are node-local, so a
// control-plane Prometheus must discover the same active registry used by the
// compute gateway rather than scrape only a single control-plane address.
func (s *server) realtimedMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "realtimed", daemonMetricsTarget("9107"))
}

// promtailMetricsDiscovery serves the control-plane Prometheus HTTP-SD
// endpoint for Promtail metrics. It reuses the active compute-node registry
// but rewrites each node's private gateway port to Promtail's private metrics
// port, keeping node replacement and drain behavior identical to the gateway
// scrape.
func (s *server) promtailMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "promtail-compute", promtailMetricsTarget)
}

func (s *server) scheddMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "schedd-compute", daemonMetricsTarget("9103"))
}

// gatewaydPublicEdgeMetricsDiscovery and cloudflaredMetricsDiscovery serve the
// app edge on every active compute node (ADR-1343 §5): gatewayd-public in
// compute edge mode on its control port, and the Cloudflare Tunnel connector
// on its metrics port. Prometheus queries them only when the cell runs the
// edge, so a node without it is never probed.
func (s *server) gatewaydPublicEdgeMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "gatewayd-public-edge", daemonMetricsTarget(daemonunitspec.ComputeEdgeControlPort))
}

func (s *server) cloudflaredMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "cloudflared", daemonMetricsTarget("20241"))
}

// s3GatewayComputeMetricsDiscovery and cloudflaredS3MetricsDiscovery serve
// the S3 gateway on every active compute node (ADR-20261031122757 §2):
// s3-gatewayd in compute mode on its control port, and the node's s3 tunnel
// connector on its metrics port. Prometheus queries them only when the cell
// runs the gateway on its compute nodes.
func (s *server) s3GatewayComputeMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "s3-gatewayd-compute", daemonMetricsTarget(daemonunitspec.ComputeObjectGatewayControlPort))
}

func (s *server) cloudflaredS3MetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "cloudflared-s3", daemonMetricsTarget(daemonunitspec.ComputeObjectGatewayConnectorMetricsPort))
}

// agentproxydNodeMetricsDiscovery serves agentproxyd on every active compute
// node, for node-placed agent egress gateways (ADR-20261117185346 amendment
// N6). Its job is agentproxyd, the gateway hosts' job, so the egress gateway
// alerts cover both; Prometheus keeps only the nodes that run a gateway and
// labels each with its gateway.
func (s *server) agentproxydNodeMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscovery(w, r, "agentproxyd", daemonMetricsTarget(daemonunitspec.AgentProxydNodeMetricsPort))
}

// forwarddMetricsDiscovery serves forwardd on every active compute node that
// publishes forward_target_url (connection-survival ADR): with its overlay
// listener on, forwardd serves metrics on that target's host, which
// nftables admits from the control plane. Other nodes keep it on loopback.
func (s *server) forwarddMetricsDiscovery(w http.ResponseWriter, r *http.Request) {
	s.metricsDiscoveryFrom(w, r, "forwardd", forwardTargetURL, daemonMetricsTarget(daemonunitspec.ForwarddMetricsPort))
}

func gatewayTargetURL(n state.ComputeNode) *string { return n.GatewayTargetURL }

func forwardTargetURL(n state.ComputeNode) *string {
	if n.ForwardTargetURL == nil || strings.TrimSpace(*n.ForwardTargetURL) == "" {
		return nil
	}
	return n.ForwardTargetURL
}

func (s *server) metricsDiscovery(w http.ResponseWriter, r *http.Request, job string, targetFn func(string) (string, bool)) {
	s.metricsDiscoveryFrom(w, r, job, gatewayTargetURL, targetFn)
}

// metricsDiscoveryFrom lists active nodes by the registry URL rawURL returns
// (nil skips the node); targetFn turns it into the scrape target.
func (s *server) metricsDiscoveryFrom(w http.ResponseWriter, r *http.Request, job string, rawURL func(state.ComputeNode) *string, targetFn func(string) (string, bool)) {
	if !isLoopbackRemote(r.RemoteAddr) {
		s.metricsDiscoveryMetrics.request(job, "forbidden")
		http.NotFound(w, r)
		return
	}
	if s.store == nil {
		s.metricsDiscoveryMetrics.request(job, "unavailable")
		http.Error(w, "metrics discovery is not configured", http.StatusServiceUnavailable)
		return
	}

	nodes, err := s.store.ListComputeNodes(r.Context(), false)
	if err != nil {
		s.metricsDiscoveryMetrics.request(job, "error")
		if s.log != nil {
			s.log.Warn("compute metrics discovery failed", "err", err)
		}
		http.Error(w, "metrics discovery is temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	configuredNodes := 0
	for _, node := range nodes {
		if node.Active && rawURL(node) != nil {
			configuredNodes++
		}
	}
	if configuredNodes > maxMetricsDiscoveryTargets {
		s.metricsDiscoveryMetrics.request(job, "error")
		if s.log != nil {
			s.log.Error("compute metrics discovery target limit exceeded",
				"job", job,
				"configured_nodes", configuredNodes,
				"target_limit", maxMetricsDiscoveryTargets)
		}
		http.Error(w, "compute metrics discovery target limit exceeded", http.StatusServiceUnavailable)
		return
	}

	groups := make([]prometheusTargetGroup, 0, len(nodes))
	registryNodes := 0
	invalidTargets := 0
	for _, node := range nodes {
		if !node.Active || rawURL(node) == nil {
			// A node without a gateway endpoint is pre-registration or
			// legacy single-box state. It is not a scrape target yet.
			continue
		}
		registryNodes++
		target, ok := targetFn(*rawURL(node))
		if !ok {
			invalidTargets++
			if s.log != nil {
				s.log.Warn("ignoring invalid metrics discovery target", "job", job, "node", node.Name)
			}
			continue
		}
		if strings.TrimSpace(node.Name) == "" {
			invalidTargets++
			if s.log != nil {
				s.log.Warn("ignoring compute metrics target without stable node name", "target", target)
			}
			continue
		}

		labels := map[string]string{
			"job":     job,
			"node":    node.Name,
			"node_id": node.ID,
		}
		if node.Region != nil && strings.TrimSpace(*node.Region) != "" {
			labels["region"] = *node.Region
		}
		if node.Zone != nil && strings.TrimSpace(*node.Zone) != "" {
			labels["zone"] = *node.Zone
		}
		groups = append(groups, prometheusTargetGroup{
			Targets: []string{target},
			Labels:  labels,
		})
	}

	s.metricsDiscoveryMetrics.request(job, "success")
	s.metricsDiscoveryMetrics.snapshot(job, registryNodes, groups, invalidTargets)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Faas-Metrics-Discovery", "compute-node-registry")
	writeJSON(w, http.StatusOK, groups)
}

// computeMetricsTarget converts the registry's canonical tcp URL into the
// host:port target Prometheus expects. Rejecting wildcard and loopback hosts
// prevents an operator mistake from turning a compute scrape into a
// control-plane self-scrape; the gateway's own endpoint validation remains
// provider-neutral and may still accept private IPs.
func computeMetricsTarget(raw string) (string, bool) {
	host, port, err := parseGatewayTargetURL(raw)
	if err != nil {
		return "", false
	}
	return net.JoinHostPort(host, port), true
}

// promtailMetricsTarget converts a compute node's canonical gateway target
// into the same host on Promtail's fixed metrics port. The gateway endpoint
// is the registry's stable private host identity; only the scrape port is
// different.
func promtailMetricsTarget(raw string) (string, bool) {
	target, ok := computeMetricsTarget(raw)
	if !ok {
		return "", false
	}
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return "", false
	}
	return net.JoinHostPort(host, "9080"), true
}

// daemonMetricsTarget keeps compute daemon discovery tied to the active node
// registry. The registered gateway endpoint supplies the private host identity;
// each daemon keeps its canonical metrics port.
func daemonMetricsTarget(port string) func(string) (string, bool) {
	return func(raw string) (string, bool) {
		target, ok := computeMetricsTarget(raw)
		if !ok {
			return "", false
		}
		host, _, err := net.SplitHostPort(target)
		if err != nil {
			return "", false
		}
		return net.JoinHostPort(host, port), true
	}
}

func isLoopbackRemote(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = strings.TrimSpace(remote)
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
