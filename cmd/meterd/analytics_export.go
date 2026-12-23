package main

import (
	"context"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/analyticsexport"
)

// startAnalyticsExport delivers product analytics events to customer
// buckets and webhooks (ADR 20261205221000 §5). Destination secrets are
// sealed to the alerting domain, so it opens them with the alert
// evaluator's identities.
func startAnalyticsExport(ctx context.Context, store any, identities func() []*agekey.Identity, log *slog.Logger) {
	runStore, ok := store.(analyticsexport.Store)
	if !ok || len(identities()) == 0 {
		log.Info("meterd: analytics export off", "store", ok)
		return
	}
	r := &analyticsexport.Runner{Store: runStore, Log: log, Identities: identities}
	go r.Run(ctx)
}
