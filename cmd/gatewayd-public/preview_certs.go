package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/edgecert"
	"github.com/onebox-faas/faas/pkg/sealdomain"
)

// previewTLSIdentityEnv is the preview-tls seal domain's identity, which only
// the control plane's gatewayd-public gets.
const previewTLSIdentityEnv = "FAAS_SEAL_DOMAIN_PREVIEW_TLS_IDENTITY_PATH"

// startPreviewCertificates keeps the sandbox preview domains' wildcard
// certificates in memory for the public edge on this host (ADR-20261225220552
// §5). Nil without the preview-tls identity, on a host with no such edge.
func startPreviewCertificates(ctx context.Context, pool *pgxpool.Pool, reg prometheus.Registerer, log *slog.Logger) (*edgecert.PreviewCertificates, error) {
	path := strings.TrimSpace(os.Getenv(previewTLSIdentityEnv))
	if path == "" || pool == nil || !api.CustomDomainTLSOnDemand() {
		return nil, nil
	}
	identities, err := sealdomain.LoadReaderIdentities(path)
	if err != nil {
		return nil, fmt.Errorf("gatewayd-public: the preview-tls identity: %w", err)
	}
	sealdomain.RegisterLoaded(reg, sealdomain.PreviewTLS, true)
	certs := &edgecert.PreviewCertificates{Identities: identities, Store: edgecert.NewPgStore(pool), Log: log}
	go certs.Watch(ctx, pool)
	log.Info("gatewayd-public: sandbox preview certificates on", "path", edgecert.PreviewCertificatePath)
	return certs, nil
}
