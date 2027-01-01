package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/purchase/x402"
	"github.com/onebox-faas/faas/pkg/state/purchases"
	"github.com/onebox-faas/faas/pkg/wire"
)

// startPurchaseWorker ends purchases that no run ends
// (ADR-20261231203032 §4), when FAAS_OUTBOUND_AGENT_PURCHASES is 1. paid_fetch
// itself is not offered before the first wallet provider.
func startPurchaseWorker(ctx context.Context, ops *wire.OpsMetrics, pool *pgxpool.Pool, log *slog.Logger) error {
	if strings.TrimSpace(os.Getenv("FAAS_OUTBOUND_AGENT_PURCHASES")) != "1" {
		return nil
	}
	networks, err := paymentNetworks(os.Getenv)
	if err != nil {
		return err
	}
	settled, err := outbound.NewPurchaseSettlements(ops.Registry())
	if err != nil {
		return fmt.Errorf("outboundd: %w", err)
	}
	log.Info("agent purchases: worker is on", "networks", len(networks))
	worker := &outbound.PurchaseWorker{Purchases: purchases.New(pool), Networks: networks, Log: log, Settled: settled}
	go worker.Run(ctx)
	return nil
}

// paymentNetworks are the nodes that say what became of a payment. Without
// one, an unknown payment on that network keeps its price held.
func paymentNetworks(getenv func(string) string) (map[string]outbound.PaymentNetwork, error) {
	out := map[string]outbound.PaymentNetwork{}
	for name, network := range map[string]string{"FAAS_OUTBOUND_BASE_RPC_URL": x402.NetworkBase, "FAAS_OUTBOUND_BASE_SEPOLIA_RPC_URL": x402.NetworkBaseSepolia} {
		raw := strings.TrimSpace(getenv(name))
		if raw == "" {
			continue
		}
		// The URL can hold a provider's key, so the error leaves it out.
		if u, err := url.Parse(raw); err != nil || u.Scheme != "https" || u.Host == "" {
			return nil, fmt.Errorf("outboundd: %s must be an https URL", name)
		}
		out[network] = &x402.Chain{URL: raw, Client: &http.Client{Timeout: 10 * time.Second}}
	}
	return out, nil
}
