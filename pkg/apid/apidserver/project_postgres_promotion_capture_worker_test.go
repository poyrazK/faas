package apidserver

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

type promotionCaptureRelayTestStore struct {
	state.Store // teststorecheck:allow exposes the optional release reader and promotion capture store the worker type-asserts
	state.ProjectReleaseSetReader
	state.ProjectPostgresPromotionCaptureStore
	comparing chan struct{}
	relayed   chan struct{}
}

func (*promotionCaptureRelayTestStore) PrunePostgresPromotionCaptures(context.Context) error {
	return nil
}

func (*promotionCaptureRelayTestStore) ClaimPostgresPromotionCapture(context.Context, string) (*state.ProjectPostgresPromotionCaptureJob, error) {
	return &state.ProjectPostgresPromotionCaptureJob{
		PostgresPromotionQueryCaptureMetadata: api.PostgresPromotionQueryCaptureMetadata{ReadyAt: time.Now()},
	}, nil
}

func (s *promotionCaptureRelayTestStore) PostgresPromotionCaptureBindingCurrent(ctx context.Context, _ state.ProjectPostgresPromotionCaptureJob) (bool, error) {
	close(s.comparing)
	<-ctx.Done()
	return false, ctx.Err()
}

func (s *promotionCaptureRelayTestStore) RelayPostgresPromotionQueryAlert(ctx context.Context, _ time.Time) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.comparing:
		close(s.relayed)
		return state.ErrNotFound
	}
}

func TestPromotionQueryAlertRelayRunsDuringCapture(t *testing.T) {
	store := &promotionCaptureRelayTestStore{comparing: make(chan struct{}), relayed: make(chan struct{})}
	s := &server{store: store, managedPostgres: &managedpostgres.Service{}, log: slog.Default()}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		s.runPostgresPromotionCaptureWorker(ctx)
	}()
	select {
	case <-store.relayed:
	case <-ctx.Done():
		t.Fatal("the alert relay did not run while a comparison was blocked")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not stop after cancellation")
	}
}
