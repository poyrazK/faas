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
	state.DeliveryAdmissionStore
	GitHubDeliveryStarted(context.Context, []string) (bool, error)
	BuildByID(context.Context, string) (state.Build, error)
	ConsumeAccountDeployRate(context.Context, string, int, time.Time) (state.AccountDeployRateSnapshot, error)
	CreateDeployment(context.Context, state.Deployment) (state.Deployment, error)
	FailSourceDeployment(context.Context, string, string) error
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
		claim, err := s.BeginDelivery(ctx, id, uuid.NewString(), nil)
		if err != nil {
			t.Fatal(err)
		}
		cancelled, cancel := context.WithCancel(claim.Context(ctx))
		cancel()
		_, err = s.CreateDeployment(cancelled, state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending})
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
		claim, err := store.BeginDelivery(ctx, id, uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String(), &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now})
		if err != nil {
			return err
		}
		defer func() {
			if err := store.ReleaseDelivery(ctx, claim); err != nil {
				t.Error(err)
			}
		}()
		_, err = store.CreateDeployment(claim.Context(ctx), state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending})
		return err
	}
	id := uuid.NewString()
	checkStarted := func(want bool) {
		t.Helper()
		if got, err := store.GitHubDeliveryStarted(ctx, []string{uuid.NewString(), id}); err != nil || got != want {
			t.Fatalf("delivery started=%v, %v, want %v", got, err, want)
		}
	}
	checkStarted(false)
	claim, err := store.BeginDelivery(ctx, id, uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String(), &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	checkStarted(true)
	if err := store.ReleaseDelivery(ctx, claim.WithSource()); err != nil {
		t.Fatal(err)
	}
	checkStarted(false)
	start, results := make(chan struct{}), make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- create(id)
		}()
	}
	close(start)
	first, second := <-results, <-results
	checkStarted(true)
	if first != nil {
		first, second = second, first
	}
	if first != nil || (!errors.Is(second, state.ErrConflict) && !errors.Is(second, state.ErrDeliveryInProgress)) {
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

func TestDeliveryLeaseRecovery(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	_, app := seedPgAccountAndApp(t, s, ctx)
	id, build := uuid.NewString(), uuid.NewSHA1(uuid.NameSpaceOID, []byte("interrupted")).String()
	rate := &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: time.Now().UTC()}
	first, err := s.BeginDelivery(ctx, id, build, rate)
	if err != nil {
		t.Fatal(err)
	}
	var busy *state.DeliveryBusyError
	if _, err = s.BeginDelivery(ctx, id, build, rate); !errors.As(err, &busy) || busy.RetryAfter < 9*time.Minute {
		t.Fatalf("missing lease delay: %v", err)
	}
	if _, err = pool.Exec(ctx, `UPDATE github_delivery_admissions SET touched_at=now()-interval '11 minutes' WHERE deployment_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	next, err := s.BeginDelivery(ctx, id, build, rate)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.ReleaseDelivery(ctx, first); err != nil {
		t.Fatal(err)
	}
	if r, err := s.ReadAccountDeployRate(ctx, app.AccountID, 1, rate.Now); err != nil || r.Used != 1 {
		t.Fatalf("lost or double charged reservation: %+v %v", r, err)
	}
	if _, err = s.CreateDeployment(next.Context(ctx), state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending}); err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateBuildWithID(ctx, build, id, state.DeploymentKindGitHub, 1, ""); err != nil {
		t.Fatal(err)
	}
	var receipts int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM github_delivery_admissions WHERE deployment_id=$1`, id).Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("queued build retained %d receipts: %v", receipts, err)
	}
}

func TestDeliveryRejectedSourceRetention(t *testing.T) {
	t.Run("memstore", func(t *testing.T) {
		s := state.NewMemStore()
		testDeliveryOrphan(t, t.Context(), s, seedMemAffinityApp(t, s))
	})
	t.Run("pgstore", func(t *testing.T) {
		s, ctx := pgStore(t)
		_, app := seedPgAccountAndApp(t, s, ctx)
		testDeliveryOrphan(t, ctx, s, app)
	})
}

func testDeliveryOrphan(t *testing.T, ctx context.Context, s deliveryRateStore, app state.App) {
	t.Helper()
	now := time.Now().UTC()
	id := uuid.NewString()
	buildID := uuid.NewSHA1(uuid.NameSpaceOID, []byte(id)).String()
	key := "sources/" + buildID + ".tar.gz"
	future := now.Add(365 * 24 * time.Hour)
	claim := func() state.DeliveryClaim {
		t.Helper()
		c, err := s.BeginDelivery(ctx, id, buildID, &state.DeliveryRate{AccountID: app.AccountID, Limit: 1, Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	check := func(at time.Time, want bool) {
		t.Helper()
		if got, err := state.SourceArchiveCollectible(ctx, s, key, at, time.Hour); err != nil || got != want {
			t.Fatalf("collectible=%v want %v: %v", got, want, err)
		}
	}
	release := func(c state.DeliveryClaim) {
		t.Helper()
		if err := s.ReleaseDelivery(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	check(future, false) // No receipt for an unknown, undated key.
	// A refusal before publication needs no receipt. Once a remote write
	// is possible, even a later pre-upload rejection must preserve it.
	release(claim())
	check(future, false)
	first := claim().WithSource()
	check(future, false)
	release(first)
	check(now.Add(time.Hour), false)
	check(future, true)
	// A sweep selected this key, but redelivery has since taken it back.
	second := claim()
	release(first)
	removed := false
	remove := func() error { removed = true; return nil }
	if ok, err := state.DeleteSourceArchive(ctx, s, key, future, time.Hour, remove); err != nil || ok || removed {
		t.Fatalf("deleted active retry: %v %v", ok, err)
	}
	if r, err := s.ConsumeAccountDeployRate(ctx, app.AccountID, 1, now.Add(2*time.Hour)); err != nil || !r.Allowed {
		t.Fatalf("next window: %+v %v", r, err)
	}
	release(second)
	if r, err := s.ReadAccountDeployRate(ctx, app.AccountID, 1, now.Add(2*time.Hour)); err != nil || r.Used != 1 {
		t.Fatalf("refund crossed window: %+v %v", r, err)
	}
	if ok, err := state.DeleteSourceArchive(ctx, s, key, future, time.Hour, remove); err != nil || !ok || !removed {
		t.Fatalf("orphan cleanup: %v %v", ok, err)
	}
	check(future, false)
	accepted, err := s.BeginDelivery(ctx, id, buildID, nil)
	if err != nil {
		t.Fatal(err)
	}
	accepted = accepted.WithSource()
	if _, err := s.CreateDeployment(accepted.Context(ctx), state.Deployment{ID: id, AppID: app.ID, Kind: state.DeploymentKindGitHub, Status: state.DeployPending}); err != nil {
		t.Fatal(err)
	}
	release(accepted) // Simulate a lost COMMIT acknowledgement.
	check(future, false)
	if err := s.FailSourceDeployment(ctx, id, "prepare failed"); err != nil {
		t.Fatal(err)
	}
	check(now.Add(time.Hour), false)
	check(future, true)
	removed = false
	if ok, err := state.DeleteSourceArchive(ctx, s, key, future, time.Hour, remove); err != nil || !ok || !removed {
		t.Fatalf("terminal handoff cleanup: %v %v", ok, err)
	}
	check(future, false)
}
