package main

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/registrycache"
)

// sandboxRegistryCacheDirDefault is under /srv/fc, the node's data disk and
// one of vmmd's ReadWritePaths; not /srv/fc/jail, which is tmpfs.
const sandboxRegistryCacheDirDefault = "/srv/fc/sandbox-registry-cache"

// sandboxRegistryCacheFromEnv reads FAAS_VMMD_SANDBOX_REGISTRY_CACHE
// (ADR-20261207161113 §6). Unset or "off": Docker sessions pull from Docker
// Hub themselves (registries or web egress). "on": vmmd serves them a
// node-local Docker Hub cache on their vsock, filled anonymously from
// FAAS_DOCKER_HUB_MIRRORS and then Docker Hub, under
// FAAS_VMMD_SANDBOX_REGISTRY_CACHE_DIR, capped at
// FAAS_VMMD_SANDBOX_REGISTRY_CACHE_GB. minFree is the node's sandbox
// free-disk floor in bytes. A bad setting is an error; a cache directory
// that cannot be opened is logged and serves no cache.
func sandboxRegistryCacheFromEnv(getenv func(string) string, minFree func() int64, reg prometheus.Registerer, log *slog.Logger) (http.Handler, error) {
	switch mode := strings.TrimSpace(getenv("FAAS_VMMD_SANDBOX_REGISTRY_CACHE")); mode {
	case "", "off":
		return nil, nil
	case "on":
	default:
		return nil, fmt.Errorf("vmmd: FAAS_VMMD_SANDBOX_REGISTRY_CACHE=%q: want off or on", mode)
	}
	dir := strings.TrimSpace(getenv("FAAS_VMMD_SANDBOX_REGISTRY_CACHE_DIR"))
	if dir == "" {
		dir = sandboxRegistryCacheDirDefault
	}
	gb := api.SandboxRegistryCacheGBDefault
	if raw := strings.TrimSpace(getenv("FAAS_VMMD_SANDBOX_REGISTRY_CACHE_GB")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.SandboxRegistryCacheGBMax {
			return nil, fmt.Errorf("vmmd: FAAS_VMMD_SANDBOX_REGISTRY_CACHE_GB=%q: want 1..%d", raw, api.SandboxRegistryCacheGBMax)
		}
		gb = n
	}
	mirrors, err := api.ParseDockerHubMirrors(getenv(api.DockerHubMirrorsEnv))
	if err != nil {
		return nil, fmt.Errorf("vmmd: %w", err)
	}
	metrics := registrycache.NewMetrics(reg)
	store, err := registrycache.OpenStore(dir, int64(gb)<<30, minFree, metrics)
	if err != nil {
		// The cache is optional: a damaged or unreadable directory leaves
		// Docker sessions pulling from Docker Hub themselves rather than
		// keeping vmmd, and every VM on the node, down. Only a bad setting
		// above stops vmmd.
		log.Error("vmmd: sandbox registry cache unavailable; Docker sessions pull without it", "dir", dir, "err", err)
		return nil, nil
	}
	log.Info("vmmd: serving Docker sessions a Docker Hub cache", "dir", dir, "cap_gb", gb, "mirrors", mirrors)
	return registrycache.New(store, mirrors, sandboxRegistryCacheClient(), metrics, log), nil
}

// sandboxRegistryCacheClient fetches from Docker Hub with bounded dials and
// header waits but no overall deadline: a layer can be gigabytes. It keeps
// the bytes as sent, since they are checked against their digest.
func sandboxRegistryCacheClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   16,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
	}}
}
