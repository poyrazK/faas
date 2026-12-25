package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/gpuendpoints"
	"github.com/onebox-faas/faas/pkg/gpuendpoints/drivers"
	"github.com/onebox-faas/faas/pkg/runtimeconfig"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

const gpuSweepInterval = 5 * time.Second

// startGPUEndpoints runs the provider side of GPU endpoints
// (ADR-20261224103256) and returns their proxy. It returns nil when no backend
// file is configured.
func startGPUEndpoints(ctx context.Context, getenv func(string) string, pool *pgxpool.Pool, metrics prometheus.Registerer, log *slog.Logger) (http.Handler, error) {
	registry, err := gpuendpoints.LoadRegistry(getenv, drivers.All())
	if err != nil {
		return nil, fmt.Errorf("outboundd: %w", err)
	}
	if registry == nil {
		return nil, nil
	}
	if err := registry.CheckSecrets(getenv); err != nil {
		return nil, fmt.Errorf("outboundd: %w", err)
	}
	identities, err := gpuSecretIdentities(getenv)
	if err != nil {
		return nil, err
	}
	policy := &gpuendpoints.LivePolicy{}
	service, err := gpuendpoints.NewService(registry, gpuendpoints.NewStore(pool), gpuendpoints.Options{
		Policy: policy.Get, Logger: log,
		// apid creates endpoints; this daemon never does.
		MaxEndpoints: func(context.Context, string) (int, error) { return 0, nil },
		Open: func(_ context.Context, sealed []byte) (string, []byte, error) {
			return secretbox.OpenBytesMulti(identities, sealed)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("outboundd: %w", err)
	}
	watcher := runtimeconfig.New(state.NewPgStore(pool), pool, []string{gpuendpoints.PolicyKey}, func(_ context.Context, _ string, value json.RawMessage, _ int64) error {
		return policy.Apply(value)
	}, log)
	watcher.Daemon = "outboundd"
	if err := watcher.Reconcile(ctx); err != nil {
		log.Warn("outboundd: GPU endpoint policy not read yet; new endpoints stay closed", "err", err)
	}
	go func() {
		if err := watcher.Run(ctx); err != nil && !runtimeconfig.IsContextDone(err) {
			log.Error("outboundd: GPU endpoint policy watcher stopped", "err", err)
		}
	}()
	if err := metrics.Register(gpuEndpointCollector{service: service}); err != nil {
		return nil, fmt.Errorf("outboundd: GPU endpoint metrics: %w", err)
	}
	go service.Run(ctx, gpuSweepInterval)
	transport := &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second, MaxIdleConnsPerHost: 32, IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: true,
	}
	return gpuendpoints.NewProxy(service, transport, log), nil
}

// gpuSecretIdentities open what apid seals to the outbound domain.
func gpuSecretIdentities(getenv func(string) string) ([]*agekey.Identity, error) {
	path := getenv("FAAS_SEAL_DOMAIN_OUTBOUND_IDENTITY_PATH")
	if path == "" {
		return nil, errors.New("outboundd: GPU endpoints need the outbound seal-domain identity")
	}
	identities, err := sealdomain.LoadReaderIdentities(path)
	if err != nil {
		return nil, fmt.Errorf("outboundd: load outbound seal-domain identity: %w", err)
	}
	return identities, nil
}

// withGPUEndpoints serves endpoint paths from gpu and the rest from next.
func withGPUEndpoints(gpu, next http.Handler) http.Handler {
	if gpu == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, gpuendpoints.PathPrefix) {
			gpu.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var (
	gpuEndpointsDesc = prometheus.NewDesc("outboundd_gpu_endpoints",
		"GPU endpoints by state and reason they are suspended.", []string{"state", "suspended"}, nil)
	gpuEndpointsUnstoppedDesc = prometheus.NewDesc("outboundd_gpu_endpoints_unstopped",
		"Deleted GPU endpoints the provider has repeatedly failed to stop.", nil, nil)
)

// gpuEndpointCollector counts endpoints when metrics are read.
type gpuEndpointCollector struct{ service *gpuendpoints.Service }

func (gpuEndpointCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- gpuEndpointsDesc
	ch <- gpuEndpointsUnstoppedDesc
}

func (c gpuEndpointCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	counts, err := c.service.Counts(ctx)
	if err != nil {
		return // a missing series is honest; zero would hide running GPUs
	}
	unstopped := int64(0)
	for _, count := range counts {
		unstopped += count.Unstopped
		ch <- prometheus.MustNewConstMetric(gpuEndpointsDesc, prometheus.GaugeValue, float64(count.Endpoints), string(count.State), string(count.Suspended))
	}
	ch <- prometheus.MustNewConstMetric(gpuEndpointsUnstoppedDesc, prometheus.GaugeValue, float64(unstopped))
}
