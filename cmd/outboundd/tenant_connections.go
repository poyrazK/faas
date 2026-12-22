package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"filippo.io/age"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/sealdomain"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// startTenantSignIns exchanges the codes customers' sign-ins bring back
// (ADR-20261027090017). Without an identity no code could be opened, so
// connections stay limited to the seller's own MCP servers.
func startTenantSignIns(ctx context.Context, pool *pgxpool.Pool, domainPath, fleetPath string, log *slog.Logger) error {
	if domainPath == "" && fleetPath == "" {
		log.Warn("tenant connections: customers cannot sign in without a sealing identity")
		return nil
	}
	identities, err := sealdomain.LoadReaderIdentities(domainPath, fleetPath)
	if err != nil {
		return fmt.Errorf("tenant connection identities: %w", err)
	}
	recipients, err := currentRecipients(domainPath, fleetPath)
	if err != nil {
		return fmt.Errorf("tenant connection recipients: %w", err)
	}
	worker := &tenantoauth.Worker{Store: tenantconnections.New(pool), Identities: identities, Recipients: recipients, Log: log}
	go worker.Run(ctx)
	return nil
}

// currentRecipients seals to what apid seals to while the domain rolls
// out: the domain, and the fleet identity for as long as this unit has it,
// so a release that holds only one of them still opens the tokens. A
// previous identity only opens.
func currentRecipients(paths ...string) ([]*age.X25519Recipient, error) {
	var out []*age.X25519Recipient
	for _, path := range paths {
		if path == "" {
			continue
		}
		id, err := secretbox.LoadHostKey(path)
		if errors.Is(err, secretbox.ErrHostKeyNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load identity %q: %w", path, err)
		}
		out = append(out, id.Recipient())
	}
	if len(out) == 0 {
		return nil, sealdomain.ErrNoIdentity
	}
	return out, nil
}
