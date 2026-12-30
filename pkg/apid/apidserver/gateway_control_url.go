package apidserver

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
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
	if urls := s.gatewayControlURLs(ctx); len(urls) > 0 {
		return urls[0]
	}
	return ""
}

func (s *server) gatewayControlURLs(ctx context.Context) []string {
	if !s.gatewaydControlFromRegistry {
		if s.gatewaydControlURL == "" {
			return nil
		}
		return []string{s.gatewaydControlURL}
	}
	if s.store == nil {
		return nil
	}
	nodes, err := s.store.ListComputeNodes(ctx, false)
	if err != nil {
		if s.log != nil {
			s.log.Warn("gateway control: list compute nodes", "err", err)
		}
		return nil
	}
	target := daemonMetricsTarget(api.GatewaydPrivateControlPort)
	var hosts []string
	for _, node := range nodes {
		if !node.Active || node.GatewayTargetURL == nil {
			continue
		}
		if hostPort, ok := target(*node.GatewayTargetURL); ok {
			hosts = append(hosts, "http://"+hostPort)
		}
	}
	if len(hosts) == 0 {
		return nil
	}
	sort.Strings(hosts)
	hosts = slices.Compact(hosts)
	next := (s.gatewayControlNext.Add(1) - 1) % uint64(len(hosts))
	return append(slices.Clone(hosts[next:]), hosts[:next]...)
}

type cacheInspectionRoster struct {
	generation int64
	targets    []responsecheck.CacheInspectionTarget
}

var errCacheInspectionRosterSettling = errors.New("serving gateway roster change is still settling")

// cacheInspectionTargets admits a roster only after older public routing
// snapshots have expired. Gateway roles do not control public eligibility.
func (s *server) cacheInspectionTargets(ctx context.Context) (cacheInspectionRoster, error) {
	if !s.gatewaydControlFromRegistry {
		if s.gatewaydControlURL == "" {
			return cacheInspectionRoster{}, nil
		}
		return cacheInspectionRoster{targets: []responsecheck.CacheInspectionTarget{{GatewayID: "local", URL: s.gatewaydControlURL}}}, nil
	}
	store, ok := optional.As[interface {
		ReadCacheInspectionRoster(context.Context) (state.CacheInspectionRoster, error)
	}](s.store)
	if !ok {
		return cacheInspectionRoster{}, errors.New("cache inspection roster observation unavailable")
	}
	discoveryCtx, cancel := context.WithTimeout(ctx, cacheInspectionTimeout)
	observed, err := store.ReadCacheInspectionRoster(discoveryCtx)
	cancel()
	if err != nil {
		return cacheInspectionRoster{}, err
	}
	if !observed.Stable {
		return cacheInspectionRoster{}, errCacheInspectionRosterSettling
	}
	if !s.cacheInspectionEdgeLeasesCurrent(ctx) {
		return cacheInspectionRoster{}, errCacheInspectionEdgeLeaseUnavailable
	}
	firstByHost := make(map[string]int)
	var targets []responsecheck.CacheInspectionTarget
	for _, node := range observed.Nodes {
		if !node.Active || strings.TrimSpace(stringValue(node.GatewayTargetURL)) == "" {
			continue
		}
		if len(targets) >= api.TrafficRuntimeObservationMaxNodes {
			return cacheInspectionRoster{}, errors.New("cache inspection gateway roster exceeds limit")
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
	return cacheInspectionRoster{generation: observed.Generation, targets: targets}, nil
}

func (s *server) observeCacheInspectionRoster(ctx context.Context) {
	store, ok := s.store.(interface {
		ObserveCacheInspectionRoster(context.Context) error
	})
	if !s.gatewaydControlFromRegistry || !ok {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		observationCtx, cancel := context.WithTimeout(ctx, cacheInspectionTimeout)
		err := store.ObserveCacheInspectionRoster(observationCtx)
		cancel()
		if err != nil && ctx.Err() == nil && s.log != nil {
			s.log.Debug("cache inspection: observe serving roster", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
