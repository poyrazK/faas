//go:build linux

package main

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/dbguest"
	"github.com/onebox-faas/faas/pkg/pgarchive"
)

func TestReceiveArchivePayloadReadyReplyDisconnect(t *testing.T) {
	guest, peer := net.Pipe()
	t.Cleanup(func() { _ = guest.Close() })
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	var g databaseGuest
	code, err := g.receiveArchivePayload(t.Context(), guest, guest, pgarchive.Request{}, false)
	if code != dbguest.ErrCodeArchiveUploadInterrupted || !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("send ready reply over closed connection: code = %q, err = %v", code, err)
	}
}

func TestCheckArchiveImportTargetQueryUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := databaseGuest{major: 17}
	request := pgarchive.Request{TargetDatabase: "app", Manifest: pgarchive.Manifest{Major: 17}}
	_, code, err := g.checkArchiveImport(ctx, request)
	if code != dbguest.ErrCodeArchivePreflightUnavailable || !errors.Is(err, context.Canceled) {
		t.Fatalf("archive preflight with unavailable PostgreSQL: code = %q, err = %v", code, err)
	}
}
