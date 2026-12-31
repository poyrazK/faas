package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	"github.com/onebox-faas/faas/pkg/storage"
)

// startContextBuilds runs the agent context resolver (ADR-20261027090019 §2)
// when FAAS_AGENTD_CONTEXT_BUILDS=1. Versions are built against the
// digest-pinned agent base image in FAAS_AGENTD_CONTEXT_BASE_REF, and
// branches resolve through githubd, which also fetches each pinned commit's
// archive into the artifact store (FAAS_STORAGE_*) for builderd. It returns
// a func that closes githubd.
func startContextBuilds(ctx context.Context, getenv func(string) string, pool *pgxpool.Pool, owner string, log *slog.Logger) (func(), error) {
	if strings.TrimSpace(getenv("FAAS_AGENTD_CONTEXT_BUILDS")) != "1" {
		return func() {}, nil
	}
	base := strings.TrimSpace(getenv("FAAS_AGENTD_CONTEXT_BASE_REF"))
	if !strings.Contains(base, "@sha256:") {
		return nil, errors.New("agentd: FAAS_AGENTD_CONTEXT_BUILDS=1 needs FAAS_AGENTD_CONTEXT_BASE_REF, the digest-pinned agent base image (name@sha256:...)")
	}
	backend, err := storage.BackendFromEnvContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("agentd: artifact store for context archives: %w", err)
	}
	github, err := dialGithubd(ctx, getenv)
	if err != nil {
		return nil, err
	}
	contexts := agentcontexts.New(pool)
	builds := &agentd.ContextBuilds{Store: contexts, Images: contexts, GitHub: github, BaseImage: base, Owner: owner, Log: log,
		Archives: &agentd.ContextArchives{Source: github, Storage: backend}}
	go builds.Run(ctx)
	log.Info("agentd: resolving agent context builds", "owner", owner, "base", base)
	return func() { _ = github.Close() }, nil
}
