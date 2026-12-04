package apidserver

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
)

// gatewayControlFromRegistryEnv makes apid reach gatewayd-internal's private
// control listener on an active compute node instead of the loopback
// FAAS_GATEWAYD_CONTROL_URL (ADR-20261022004500). A split control plane runs
// no gatewayd-internal, so the loopback default refused every MCP replica
// probe and qualification there (Hunt 11 H11-31, Hunt 12 H12-9).
const gatewayControlFromRegistryEnv = "FAAS_GATEWAYD_CONTROL_FROM_REGISTRY"

// WithGatewaydControlFromRegistry turns on per-request compute-node
// resolution of the gateway control URL.
func (s *server) WithGatewaydControlFromRegistry(on bool) *server {
	s.gatewaydControlFromRegistry = on
	return s
}

// gatewayControlURL is the base URL of a gatewayd-internal control listener
// for one request: the configured URL on a single box, or, with
// FAAS_GATEWAYD_CONTROL_FROM_REGISTRY, the private control port of an active
// compute node taken in turn. Any node serves these routes: the MCP probes
// and response checks forward to the target instance's own node, and the
// streaming-cap rules are the same everywhere. "" means unavailable.
func (s *server) gatewayControlURL(ctx context.Context) string {
	if !s.gatewaydControlFromRegistry {
		return s.gatewaydControlURL
	}
	if s.store == nil {
		return ""
	}
	nodes, err := s.store.ListComputeNodes(ctx, false)
	if err != nil {
		if s.log != nil {
			s.log.Warn("gateway control: list compute nodes", "err", err)
		}
		return ""
	}
	target := daemonMetricsTarget(api.GatewaydPrivateControlPort)
	var hosts []string
	for _, node := range nodes {
		if !node.Active || node.GatewayTargetURL == nil {
			continue
		}
		if hostPort, ok := target(*node.GatewayTargetURL); ok {
			hosts = append(hosts, hostPort)
		}
	}
	if len(hosts) == 0 {
		return ""
	}
	sort.Strings(hosts)
	next := s.gatewayControlNext.Add(1) - 1
	return "http://" + hosts[next%uint64(len(hosts))]
}

// cacheInspectionTargets follows the public proxy roster. An active gateway
// can serve traffic before it has a role in the registry.
func (s *server) cacheInspectionTargets(ctx context.Context) ([]responsecheck.CacheInspectionTarget, error) {
	if !s.gatewaydControlFromRegistry {
		if s.gatewaydControlURL == "" {
			return nil, nil
		}
		return []responsecheck.CacheInspectionTarget{{GatewayID: "local", URL: s.gatewaydControlURL}}, nil
	}
	nodes, err := s.store.ActiveComputeNodes(ctx)
	if err != nil {
		return nil, err
	}
	firstByHost := make(map[string]int)
	var targets []responsecheck.CacheInspectionTarget
	for _, node := range nodes {
		if !node.Active || strings.TrimSpace(stringValue(node.GatewayTargetURL)) == "" {
			continue
		}
		if len(targets) >= api.TrafficRuntimeObservationMaxNodes {
			return nil, errors.New("cache inspection gateway roster exceeds limit")
		}
		index := len(targets)
		targets = append(targets, responsecheck.CacheInspectionTarget{GatewayID: node.ID})
		host, _, err := parseGatewayTargetURL(*node.GatewayTargetURL)
		if err != nil {
			continue
		}
		identity := strings.ToLower(strings.TrimSuffix(host, "."))
		if addr, err := netip.ParseAddr(host); err == nil {
			identity = addr.Unmap().String()
		}
		if previous, duplicate := firstByHost[identity]; duplicate {
			// A shared listener cannot prove which registry entry answered.
			// Keep every ambiguous gateway in the roster as unavailable.
			targets[previous].URL = ""
			continue
		}
		firstByHost[identity] = index
		endpoint := url.URL{Scheme: "http", Host: net.JoinHostPort(host, api.GatewaydPrivateControlPort)}
		targets[index].URL = endpoint.String()
	}
	return targets, nil
}
