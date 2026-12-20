package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// startContextBuilds runs the agent context resolver (ADR-20261027090019 §2)
// when FAAS_AGENTD_CONTEXT_BUILDS=1. Versions are built against the
// digest-pinned agent base image in FAAS_AGENTD_CONTEXT_BASE_REF, and
// branches resolve through githubd. It returns a func that closes githubd.
func startContextBuilds(ctx context.Context, getenv func(string) string, pool *pgxpool.Pool, owner string, log *slog.Logger) (func(), error) {
	if strings.TrimSpace(getenv("FAAS_AGENTD_CONTEXT_BUILDS")) != "1" {
		return func() {}, nil
	}
	base := strings.TrimSpace(getenv("FAAS_AGENTD_CONTEXT_BASE_REF"))
	if !strings.Contains(base, "@sha256:") {
		return nil, errors.New("agentd: FAAS_AGENTD_CONTEXT_BUILDS=1 needs FAAS_AGENTD_CONTEXT_BASE_REF, the digest-pinned agent base image (name@sha256:...)")
	}
	github, err := dialGithubd(ctx, getenv)
	if err != nil {
		return nil, err
	}
	builds := &agentd.ContextBuilds{Store: agentcontexts.New(pool), GitHub: github, BaseImage: base, Owner: owner, Log: log}
	go builds.Run(ctx)
	log.Info("agentd: resolving agent context builds", "owner", owner, "base", base)
	return func() { _ = github.Close() }, nil
}
