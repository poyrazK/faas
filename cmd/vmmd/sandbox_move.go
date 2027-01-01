package main

// adr: 20270101150000 — live sandbox moves: a vmmd fetches a session's
// captures straight from the vmmd of the node it moves from.

import (
	"context"
	"crypto/tls"
	"log/slog"

	"google.golang.org/grpc"

	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/overlay"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// enableSandboxMoves gives server its part in live moves when the switch is
// on and this node has an identity its peers can verify. Rounds a previous
// vmmd left belong to no move and are deleted either way.
func enableSandboxMoves(cfg *Config, server *vmmdgrpc.Server, volumes *fcvm.SandboxVolumes, peerTLS *tls.Config, log *slog.Logger) {
	moves := fcvm.NewSandboxMoves(fcvm.DefaultSandboxMoveRoot, volumes)
	if err := moves.Clear(); err != nil {
		log.Warn("vmmd: clear sandbox move rounds", "err", err)
	}
	if !cfg.SandboxLiveMove {
		return
	}
	if peerTLS == nil {
		log.Warn("vmmd: live sandbox moves stay off: this node has no client certificate for its peers")
		return
	}
	server.WithSandboxMoves(moves, func(ctx context.Context, target, node string) (*grpc.ClientConn, error) {
		return overlay.DialNode(ctx, overlay.New(target), wire.ExpectPeerCN(peerTLS, node))
	})
	log.Info("vmmd: live sandbox moves on")
}
