package apidserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/onebox-faas/faas/internal/gatewayinventory"
	"github.com/onebox-faas/faas/pkg/api"
	"golang.org/x/sync/errgroup"
)

const cacheInspectionEdgeTargetsEnv = "FAAS_CACHE_INSPECTION_EDGE_TARGETS"

var errCacheInspectionEdgeLeaseUnavailable = errors.New("public edge inventory lease capability not verified")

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

// Check the ingress topology rather than the active gateway list. A removed
// gateway's public edge can still be serving, particularly during a rollout.
func checkCacheInspectionEdgeLeases(ctx context.Context, targets []string) bool {
	if len(targets) == 0 {
		return false
	}
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(8)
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
