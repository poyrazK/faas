package main

import (
	"context"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sandboxtelemetry"
)

// startSandboxTelemetry sends sandbox metrics and lifecycle events to
// customers' OpenTelemetry endpoints (ADR-20261226103000 §4). Their headers
// are sealed to the alerting domain, as analytics export secrets are.
func startSandboxTelemetry(ctx context.Context, store sandboxtelemetry.Store, identities func() []*agekey.Identity, log *slog.Logger) {
	r := &sandboxtelemetry.Runner{Store: store, Log: log, Identities: identities}
	go r.Run(ctx)
}
