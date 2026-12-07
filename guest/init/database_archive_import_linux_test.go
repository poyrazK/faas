//go:build linux

package main

import (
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
