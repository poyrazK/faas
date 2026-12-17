package state_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeliveryCreateRejection(t *testing.T) {
	for _, err := range []error{
		api.ErrStoredWorkflowDefinitionsQuota(api.PlanPro, 1, 2),
		&pgconn.PgError{Code: pgerrcode.SerializationFailure},
		&state.TrafficPolicyAnalysisError{Scope: "time"},
		state.ErrInvalidArgument,
	} {
		if !state.DeploymentCreateRejected(fmt.Errorf("create deployment: %w", err)) {
			t.Errorf("missed definite refusal %v", err)
		}
	}
	if state.DeploymentCreateRejected(errors.New("commit reply lost")) {
		t.Fatal("transport failure treated as definite rejection")
	}
}

type deliveryRateStore interface {
	CreateDeployment(context.Context, state.Deployment) (state.Deployment, error)
	DeploymentByID(context.Context, string) (state.Deployment, error)
	ReadAccountDeployRate(context.Context, string, int, time.Time) (state.AccountDeployRateSnapshot, error)
}

func TestDeliveryRateCommitsOnce(t *testing.T) {
	t.Run("memstore", func(t *testing.T) {
		s := state.NewMemStore()
		testDeliveryRate(t, t.Context(), s, seedMemAffinityApp(t, s))
	})
	t.Run("pgstore", func(t *testing.T) {
		s, ctx := pgStore(t)
		_, app := seedPgAccountAndApp(t, s, ctx)
		// A cancelled request fails before the first read. The store knows
		// no COMMIT was attempted even though cancellation alone is ambiguous.
		id := uuid.NewString()
		cancelled, cancel := context.WithCancel(state.ContextWithDeliveryRate(ctx, id, app.AccountID, 1, time.Now()))
		cancel()
		_, err := s.CreateDeployment(cancelled, state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending})
		if !errors.Is(err, context.Canceled) || !state.DeploymentCreateRejected(err) {
			t.Fatalf("failure before the first read should undo delivery settings: %v", err)
		}
		testDeliveryRate(t, ctx, s, app)
	})
}

func testDeliveryRate(t *testing.T, ctx context.Context, store deliveryRateStore, app state.App) {
	t.Helper()
	now := time.Now().UTC()
	create := func(id string) error {
		createCtx := state.ContextWithDeliveryRate(ctx, id, app.AccountID, 1, now)
		_, err := store.CreateDeployment(createCtx, state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending})
		return err
	}
	id := uuid.NewString()
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- create(id)
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	if first != nil || !errors.Is(second, state.ErrConflict) {
		t.Fatalf("concurrent delivery results = %v, %v", first, second)
	}
	other := uuid.NewString()
	var rate *state.DeliveryRateLimitError
	if err := create(other); !errors.As(err, &rate) || !state.DeploymentCreateRejected(err) {
		t.Fatalf("second delivery should be rejected: %v", err)
	}
	if _, err := store.DeploymentByID(ctx, other); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("refused deployment persisted: %v", err)
	}
	if d, err := store.DeploymentByID(ctx, id); err != nil || d.Status != state.DeployPending {
		t.Fatalf("refused deployment superseded original: %+v, %v", d, err)
	}
	if r, err := store.ReadAccountDeployRate(ctx, app.AccountID, 1, now); err != nil || r.Used != 1 {
		t.Fatalf("rate = %+v, %v", r, err)
	}
}
