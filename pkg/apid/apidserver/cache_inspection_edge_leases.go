package apidserver

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/semaphore"
)

const (
	cacheInspectionEdgeTargetsEnv  = "FAAS_CACHE_INSPECTION_EDGE_TARGETS"
	cacheInspectionEdgeInventory   = "/etc/faas/cache-inspection-edge-targets"
	cacheInspectionEdgeMaxBytes    = 1 << 20
	cacheInspectionEdgeProbeWaves  = 2
	cacheInspectionEdgeProbeBudget = 5 * time.Second
)

var errCacheInspectionEdgeLeaseUnavailable = errors.New("public edge inventory lease capability not verified")
var cacheInspectionEdgeWorkers = semaphore.NewWeighted((api.TrafficRuntimeObservationMaxNodes + cacheInspectionEdgeProbeWaves - 1) / cacheInspectionEdgeProbeWaves)

var cacheInspectionEdgeClient = &http.Client{
	Transport: &http.Transport{IdleConnTimeout: 30 * time.Second},
	Timeout:   2 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func parseCacheInspectionEdgeTargets(config string) []string {
	entries := strings.Split(config, ",")
	if len(entries) > api.TrafficRuntimeObservationMaxNodes {
		return nil
	}
	targets := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		host, port, err := net.SplitHostPort(strings.TrimSpace(entry))
		number, portErr := strconv.ParseUint(port, 10, 16)
		if err != nil || portErr != nil || number == 0 || host == "" || strings.ContainsAny(host, " /\\@?#\t\r\n") {
			return nil
		}
		endpoint := url.URL{Scheme: "http", Host: net.JoinHostPort(host, port), Path: gatewayinventory.ControlPath}
		target := endpoint.String()
		if !seen[target] {
			seen[target] = true
			targets = append(targets, target)
		}
	}
	return targets
}

func (s *server) cacheInspectionLeaseTargets() []string {
	if s.cacheInspectionEdgeTargetsFile == "" {
		return s.cacheInspectionEdgeTargets
	}
	file, err := os.Open(s.cacheInspectionEdgeTargetsFile) //nolint:forbidigo // APID reads only the fixed operator-managed inventory; requests supply no path.
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	contents, err := io.ReadAll(io.LimitReader(file, cacheInspectionEdgeMaxBytes+1))
	if err != nil || len(contents) > cacheInspectionEdgeMaxBytes {
		return nil
	}
	return parseCacheInspectionEdgeTargets(string(contents))
}

func (s *server) cacheInspectionEdgeLeasesCurrent(ctx context.Context) bool {
	targets := s.cacheInspectionLeaseTargets()
	ctx, cancel := context.WithTimeout(ctx, cacheInspectionEdgeProbeBudget)
	defer cancel()
	return checkCacheInspectionEdgeLeases(ctx, targets) && slices.Equal(targets, s.cacheInspectionLeaseTargets())
}

// Check the ingress topology rather than the active gateway list. A removed
// gateway's public edge can still be serving, particularly during a rollout.
func checkCacheInspectionEdgeLeases(ctx context.Context, targets []string) bool {
	if len(targets) == 0 {
		return false
	}
	// Finish within two waves of per-listener deadlines, even at the
	// maximum roster size. Share the worker budget across API requests.
	parallel := min(len(targets), max(8, (len(targets)+cacheInspectionEdgeProbeWaves-1)/cacheInspectionEdgeProbeWaves))
	if err := cacheInspectionEdgeWorkers.Acquire(ctx, int64(parallel)); err != nil {
		return false
	}
	defer cacheInspectionEdgeWorkers.Release(int64(parallel))
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(parallel)
	for _, target := range targets {
		group.Go(func() error {
			request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
			if err != nil {
				return err
			}
			response, err := cacheInspectionEdgeClient.Do(request)
			if err != nil {
				return err
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusNoContent || response.Header.Get(gatewayinventory.Header) != "1" {
				return errCacheInspectionEdgeLeaseUnavailable
			}
			return nil
		})
	}
	return group.Wait() == nil
}
