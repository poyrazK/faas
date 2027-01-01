package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state/agentsetups"
	"github.com/onebox-faas/faas/pkg/storage"
)

// withSetups gives runs their setups (ADR-20261231150500). New ones are asked
// for with FAAS_AGENTD_RUN_SETUPS=1 and built on the digest-pinned agent base
// image in FAAS_AGENTD_CONTEXT_BASE_REF. It returns a func that closes githubd.
func withSetups(ctx context.Context, getenv func(string) string, pool *pgxpool.Pool, replica *agentd.Agentd, log *slog.Logger) (func(), error) {
	setups := &agentd.Setups{Store: agentsetups.New(pool), Open: openOnce()}
	replica.WithSetups(setups)
	if strings.TrimSpace(getenv("FAAS_AGENTD_RUN_SETUPS")) != "1" {
		return func() {}, nil
	}
	base := strings.TrimSpace(getenv("FAAS_AGENTD_CONTEXT_BASE_REF"))
	if !strings.Contains(base, "@sha256:") || strings.TrimSpace(getenv("FAAS_AGENTD_CHECKOUTS")) != "1" {
		return nil, errors.New("agentd: FAAS_AGENTD_RUN_SETUPS=1 needs FAAS_AGENTD_CHECKOUTS=1 and FAAS_AGENTD_CONTEXT_BASE_REF, the digest-pinned agent base image (name@sha256:...)")
	}
	github, err := dialGithubd(ctx, getenv)
	if err != nil {
		return nil, err
	}
	setups.BaseImage, setups.Source = base, github
	log.Info("agentd: run setups enabled", "base", base)
	return func() { _ = github.Close() }, nil
}

// openOnce opens the artifact store when it is first needed, and tries again
// after a failure.
func openOnce() func(context.Context) (storage.StorageBackend, error) {
	var mu sync.Mutex
	var backend storage.StorageBackend
	return func(ctx context.Context) (storage.StorageBackend, error) {
		mu.Lock()
		defer mu.Unlock()
		if backend == nil {
			var err error
			if backend, err = storage.BackendFromEnvContext(ctx); err != nil {
				return nil, err
			}
		}
		return backend, nil
	}
}
