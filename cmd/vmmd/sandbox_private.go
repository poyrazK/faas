package main

import (
	"context"
	"net"

	"github.com/onebox-faas/faas/pkg/sandboxprivate"
)

// dialSandboxPrivate opens this node's gatewayd-internal for one private
// connection of a sandbox session (ADR-20261223130000 §2).
func dialSandboxPrivate(ctx context.Context) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", sandboxprivate.DefaultSocket)
}
