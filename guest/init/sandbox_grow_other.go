//go:build !linux

package main

import (
	"errors"
	"log/slog"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// growSandboxLayer needs a Linux guest.
func growSandboxLayer(*slog.Logger) (sandboxproto.GrowWorkspaceResult, error) {
	return sandboxproto.GrowWorkspaceResult{}, errors.New("grow_workspace needs a Linux guest")
}
