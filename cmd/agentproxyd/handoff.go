package main

// adr: 20261117185346 amendment 2026-12-29 — `systemctl reload` (SIGUSR2)
// hands the proxy to a new generation (ADR-1736): the successor takes the
// listening sockets and the registrations, and this generation finishes the
// connections it carries for up to api.HandoffDrainMaxSeconds.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/wire"
)

// takeHandoffTimeout bounds how long a successor waits for its
// predecessor's registrations.
const takeHandoffTimeout = 10 * time.Second

// handoffSocket is where generation pid serves its registrations.
func handoffSocket(dir string, pid int) string {
	return filepath.Join(dir, fmt.Sprintf("handoff-%d.sock", pid))
}

// takeHandoff loads the predecessor's registrations, if this process is a
// successor. Without them every VM would be refused until vmmd renews, so an
// error ends the successor and the predecessor keeps serving.
func takeHandoff(ctx context.Context, dir string, registry *agentproxy.Registry, log *slog.Logger) error {
	parent, ok := wire.HandoffParent()
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, takeHandoffTimeout)
	defer cancel()
	adopted, offered, err := agentproxy.TakeHandoff(ctx, handoffSocket(dir, parent), registry, log)
	if err != nil {
		return err
	}
	log.Info("agentproxyd: took the previous generation's registrations", "adopted", adopted, "offered", offered)
	return nil
}

// watchHandoffs starts a successor on each SIGUSR2 until one serves, then
// closes the returned channel. Registrations are held back from the moment
// the successor may copy them until it serves or has failed.
func watchHandoffs(ctx context.Context, dir string, registry *agentproxy.Registry, log *slog.Logger) <-chan struct{} {
	done := make(chan struct{})
	if dir == "" {
		return done
	}
	requests := wire.HandoffRequests(ctx)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-requests:
			}
			thaw, stop := func(bool) {}, func() {}
			prepare := func() {
				thaw = registry.Freeze()
				serving, err := agentproxy.ServeHandoff(handoffSocket(dir, os.Getpid()), registry)
				if err != nil {
					// The successor finds no socket and gives up.
					log.Error("agentproxyd: hand-off", "err", err)
					return
				}
				stop = serving
			}
			_, err := wire.Handoff(ctx, wire.HandoffOptions{Log: log, Prepare: prepare})
			thaw(err == nil)
			if err != nil {
				stop()
				log.Warn("agentproxyd: hand-off failed; this generation keeps serving", "err", err)
				continue
			}
			// The socket stays for the successor's broker changes until this
			// generation exits.
			close(done)
			return
		}
	}()
	return done
}
