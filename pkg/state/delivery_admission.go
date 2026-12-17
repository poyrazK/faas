package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

type deliveryRateKey struct{}
type deliveryRate struct {
	deploymentID, accountID string
	limit                   int
	now                     time.Time
}

// ContextWithDeliveryRate binds one charge to creation of the deterministic
// delivery/app deployment. A failed upload never reaches it. A concurrent
// duplicate loses the unique insert and cannot commit another charge.
func ContextWithDeliveryRate(ctx context.Context, deploymentID, accountID string, limit int, now time.Time) context.Context {
	return context.WithValue(ctx, deliveryRateKey{}, deliveryRate{deploymentID, accountID, limit, now})
}

func deliveryRateForCreate(ctx context.Context, id string) (deliveryRate, error) {
	r, ok := ctx.Value(deliveryRateKey{}).(deliveryRate)
	if !ok {
		return deliveryRate{}, nil
	}
	if id == "" || id != r.deploymentID {
		return deliveryRate{}, ErrInvalidArgument
	}
	var err error
	r.now, err = validateDeployRateInput(r.accountID, r.limit, r.now)
	return r, err
}

// DeliveryRateLimitError reports a refusal before any deployment is committed.
type DeliveryRateLimitError struct {
	Snapshot AccountDeployRateSnapshot
}

func (e *DeliveryRateLimitError) Error() string {
	return fmt.Sprintf("deploy rate limit %d reached; resets at %s", e.Snapshot.Limit, e.Snapshot.WindowResetsAt.UTC().Format(time.RFC3339))
}

func checkDeliveryRate(snapshot AccountDeployRateSnapshot, err error) error {
	if err != nil {
		return err
	}
	if !snapshot.Allowed {
		return &DeliveryRateLimitError{Snapshot: snapshot}
	}
	return nil
}

// Record the write boundary where it is known. In particular, a connection
// error while reading deployment inputs cannot mean a lost COMMIT response.
// Keep the underlying cause visible for retry, conflict and API mappings.
type deliveryWriteError struct {
	cause           error
	commitAttempted bool
}

func (e *deliveryWriteError) Error() string { return e.cause.Error() }
func (e *deliveryWriteError) Unwrap() error { return e.cause }

func deliveryWriteFailure(ctx context.Context, err error, commitAttempted bool) error {
	if err == nil || ctx.Value(deliveryRateKey{}) == nil {
		return err
	}
	var failure *deliveryWriteError
	if errors.As(err, &failure) {
		return err
	}
	return &deliveryWriteError{cause: err, commitAttempted: commitAttempted}
}

// DeploymentCreateRejected distinguishes a definitive refusal or transaction
// abort from a lost commit acknowledgement. Unknown transport errors must
// preserve the source and settings until delivery recovery can check the row.
func DeploymentCreateRejected(err error) bool {
	var failure *deliveryWriteError
	if errors.As(err, &failure) && !failure.commitAttempted {
		return true
	}
	var rate *DeliveryRateLimitError
	var analysis *TrafficPolicyAnalysisError
	var pgErr *pgconn.PgError
	return api.AsProblem(err) != nil || errors.As(err, &rate) || errors.As(err, &analysis) ||
		errors.Is(err, ErrReleaseReviewChanged) || errors.Is(err, ErrInvalidArgument) ||
		errors.Is(err, ErrNotFound) || errors.Is(err, pgx.ErrTxCommitRollback) ||
		(errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.SerializationFailure || pgErr.Code == pgerrcode.DeadlockDetected))
}
