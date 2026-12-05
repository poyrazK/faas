//go:build !linux

package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// growSandboxLayer needs a Linux guest.
func growSandboxLayer(context.Context, *slog.Logger, int64) (sandboxproto.GrowWorkspaceResult, error) {
	return sandboxproto.GrowWorkspaceResult{}, errors.New("grow_workspace needs a Linux guest")
}
