package releaserouting

import (
	"context"
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/state"
)

type handlerRetryWakeHealthReader func(context.Context) (state.ReleaseEventRoutingHandlerRetryWakeHealth, error)

func (read handlerRetryWakeHealthReader) ReadReleaseEventRoutingHandlerRetryWakeHealth(ctx context.Context) (state.ReleaseEventRoutingHandlerRetryWakeHealth, error) {
	return read(ctx)
}

func TestHandlerRetryWakeHealthOmitsFailedReads(t *testing.T) {
	var readErr error
	read := handlerRetryWakeHealthReader(func(ctx context.Context) (state.ReleaseEventRoutingHandlerRetryWakeHealth, error) {
		if _, bounded := ctx.Deadline(); !bounded || !state.IsBackgroundWork(ctx) {
			t.Error("expected the scrape read to be bounded and routed as background work")
		}
		return state.ReleaseEventRoutingHandlerRetryWakeHealth{ReadyWakes: 1, OldestReadyWakeSeconds: 45}, readErr
	})
	registry := prometheus.NewRegistry()
	registry.MustRegister(NewHandlerRetryWakeHealthCollector(read, nil))

	families, err := registry.Gather()
	if err != nil || len(families) != 2 {
		t.Fatalf("healthy scrape returned %d metric families, err %v", len(families), err)
	}
	readErr = errors.New("database unavailable")
	families, err = registry.Gather()
	if err != nil || len(families) != 0 {
		t.Fatalf("failed scrape returned %d metric families, err %v", len(families), err)
	}
}
