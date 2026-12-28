package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// startTenantEndings runs while connections are switched off: a tenant can
// still be deleted and a connection revoked, and the provider has to be told.
// It must not keep outboundd from starting.
func startTenantEndings(ctx context.Context, pool *pgxpool.Pool, domainPath, fleetPath string, log *slog.Logger) {
	worker, err := newTenantWorker(pool, domainPath, fleetPath, log)
	if err != nil {
		log.Error("tenant connections: ended connections are not revoked at the providers", "err", err)
	} else if worker != nil {
		go worker.RunEndings(ctx)
	}
}

// startTenantSignIns exchanges the codes customers' sign-ins bring back
// (ADR-20261027090017). Without an identity no code could be opened, so
// connections stay limited to the seller's own MCP servers.
//
// The worker it returns also gives runs their tenants' grants; it is nil
// without an identity.
func startTenantSignIns(ctx context.Context, pool *pgxpool.Pool, domainPath, fleetPath string, log *slog.Logger) (*tenantoauth.Worker, error) {
	worker, err := newTenantWorker(pool, domainPath, fleetPath, log)
	if err != nil {
		return nil, err
	}
	if worker == nil {
		log.Warn("tenant connections: customers cannot sign in without a sealing identity")
		return nil, nil
	}
	go worker.Run(ctx)
	return worker, nil
}

// newTenantWorker is nil without an identity.
func newTenantWorker(pool *pgxpool.Pool, domainPath, fleetPath string, log *slog.Logger) (*tenantoauth.Worker, error) {
	if domainPath == "" && fleetPath == "" {
		return nil, nil
	}
	identities, err := sealdomain.LoadReaderIdentities(domainPath, fleetPath)
	if err != nil {
		return nil, fmt.Errorf("tenant connection identities: %w", err)
	}
	recipients, err := currentRecipients(domainPath, fleetPath)
	if err != nil {
		return nil, fmt.Errorf("tenant connection recipients: %w", err)
	}
	return &tenantoauth.Worker{Store: tenantconnections.New(pool), Identities: identities, Recipients: recipients, HTTP: tenantoauth.NewClient(), Log: log}, nil
}

// currentRecipients seals to what apid seals to while the domain rolls
// out: the domain, and the fleet identity for as long as this unit has it,
// so a release that holds only one of them still opens the tokens. A
// previous identity only opens.
func currentRecipients(paths ...string) ([]*agekey.Recipient, error) {
	var out []*agekey.Recipient
	for _, path := range paths {
		if path == "" {
			continue
		}
		ids, err := sealdomain.LoadReaderIdentities(path)
		if errors.Is(err, sealdomain.ErrNoIdentity) {
			continue
		}
		if err != nil {
			return nil, err
		}
		// The current identity comes before its previous twin.
		out = append(out, ids[0].Recipient())
	}
	if len(out) == 0 {
		return nil, sealdomain.ErrNoIdentity
	}
	return out, nil
}
