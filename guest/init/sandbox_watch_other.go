//go:build !linux

package main

import (
	"context"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// fileWatch needs inotify, which only a Linux guest has.
func (s *sandboxServer) fileWatch(context.Context, sandboxproto.Request, *sandboxproto.Call) (any, error) {
	return nil, sandboxError(sandboxproto.CodeUnsupported, "files watch needs a Linux guest")
}
