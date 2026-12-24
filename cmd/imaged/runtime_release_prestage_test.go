package main

// adr: 736

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

type blockedPrestage struct{ started, cleaned chan struct{} }

func (p blockedPrestage) PrestageRuntimeReleases(ctx context.Context, _ string, _ func(string) string) {
	close(p.started)
	<-ctx.Done()
	close(p.cleaned)
}

// Startup goes on while a base is pulled, and shutdown cancels the pull and
// lets it remove its staging objects.
func TestRuntimeReleasePrestageRunsBesideStartup(t *testing.T) {
	p := blockedPrestage{started: make(chan struct{}), cleaned: make(chan struct{})}
	stop := startRuntimeReleasePrestage(t.Context(), p, "amd64", func(string) string { return "" }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	select {
	case <-p.started:
	case <-time.After(10 * time.Second):
		t.Fatal("pre-stage did not start")
	}
	select {
	case <-p.cleaned:
		t.Fatal("pre-stage ended before shutdown")
	default:
	}
	stop()
	select {
	case <-p.cleaned:
	default:
		t.Fatal("stop returned before the pre-stage cleaned up")
	}
}
