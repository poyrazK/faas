//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxServicesCalls bounds the calls processes in the session hold open.
// They have their own bound, so they never take the host's.
const sandboxServicesCalls = 8

// serveSandboxServices lets the session's processes manage its named
// services (ADR-20270101160500 §5).
func serveSandboxServices(ctx context.Context, srv *sandboxServer, path string, log *slog.Logger) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return fmt.Errorf("listen on the services socket: %w", err)
	}
	if err := os.Chmod(path, 0o666); err != nil { //nolint:gosec // any user of the session may ask; what it may do follows from its uid.
		return errors.Join(err, ln.Close())
	}
	slots := make(chan struct{}, sandboxServicesCalls)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				log.Warn("sandbox: services socket", "err", err)
				return
			}
			slots <- struct{}{}
			go func() {
				defer func() { <-slots }()
				serveSandboxServicesConn(ctx, srv, conn, log)
			}()
		}
	}()
	return nil
}

func serveSandboxServicesConn(ctx context.Context, srv *sandboxServer, conn net.Conn, log *slog.Logger) {
	uid, err := peerUID(conn)
	if err != nil {
		log.Debug("sandbox: services peer", "err", err)
		_ = conn.Close()
		return
	}
	handler := func(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
		return srv.servicesFromInside(ctx, req, call, uid == 0)
	}
	if err := sandboxproto.Serve(ctx, conn, handler); err != nil && !errors.Is(err, context.Canceled) {
		log.Debug("sandbox: services call", "err", err)
	}
}

// peerUID is the user of the process at the other end.
func peerUID(conn net.Conn) (uint32, error) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *unix.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) { cred, credErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}
