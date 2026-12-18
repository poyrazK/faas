package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

var githubDeliveryNamespace = uuid.NewSHA1(uuid.NameSpaceURL, []byte("gregale.dev/github-delivery/v1"))

// GitHubDeliveryIDs ties a native webhook deployment and build to one delivery and app.
func GitHubDeliveryIDs(deliveryID, appID string) (deploymentID, buildID string) {
	key := deliveryID + "\x00" + appID
	return uuid.NewSHA1(githubDeliveryNamespace, []byte(key+"\x00deployment")).String(),
		uuid.NewSHA1(githubDeliveryNamespace, []byte(key+"\x00build")).String()
}

// GitHubDeliveryStarted checks a whole push in one snapshot. Either an
// outstanding writer or a committed deployment needs recovery at the bridge.
// A released source-retention receipt alone does not own a quota slot.
func (m *MemStore) GitHubDeliveryStarted(ctx context.Context, ids []string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, ok := m.deployments[id]; ok || m.deliveryClaims[id].token != "" {
			return true, nil
		}
	}
	return false, nil
}

func (s *PgStore) GitHubDeliveryStarted(ctx context.Context, ids []string) (bool, error) {
	var started bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deployments WHERE id=ANY($1::uuid[]))
		OR EXISTS (SELECT 1 FROM github_delivery_admissions WHERE deployment_id=ANY($1::uuid[]) AND token IS NOT NULL)`, ids).Scan(&started)
	return started, mapErr(err)
}

// DeliveryRate specifies the owner's fixed window. A nil rate still requires
// exclusive publication for an unmetered idempotent submission.
type DeliveryRate struct {
	AccountID string
	Limit     int
	Now       time.Time
}

type DeliveryAdmissionStore interface {
	BeginDelivery(context.Context, string, string, *DeliveryRate) (DeliveryClaim, error)
	ReleaseDelivery(context.Context, DeliveryClaim) error
}

// One token owns both the quota reservation and the deterministic source key.
// Only committing the matching deployment can turn the reservation into usage.
type DeliveryClaim struct {
	deploymentID, buildID, token, accountID string
	windowStart, touched                    time.Time
	rate                                    AccountDeployRateSnapshot
	sourcePossible                          bool
}

type deliveryClaimKey struct{}

var ErrDeliveryInProgress = errors.New("delivery admission already in progress")

// DeliveryBusyError reports how long the previous writer still owns the key.
type DeliveryBusyError struct{ RetryAfter time.Duration }

func (e *DeliveryBusyError) Error() string { return ErrDeliveryInProgress.Error() }
func (e *DeliveryBusyError) Unwrap() error { return ErrDeliveryInProgress }

// Leave ample room for settings and a full-size source upload. The uploader
// has a shorter deadline than recovery, so a stale worker cannot publish.
const deliveryLease = 10 * time.Minute

func (c DeliveryClaim) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, deliveryClaimKey{}, c)
}

// ReservedDeliveryRate returns the rate already charged by this submission.
func ReservedDeliveryRate(ctx context.Context) (AccountDeployRateSnapshot, bool) {
	c, ok := ctx.Value(deliveryClaimKey{}).(DeliveryClaim)
	return c.rate, ok && c.accountID != ""
}

// WithSource retains evidence of a possible remote write, including an
// ambiguous PUT. Timestamped build keys already carry their retention date.
func (c DeliveryClaim) WithSource() DeliveryClaim {
	if id, err := uuid.Parse(c.buildID); err == nil && id.Version() == 5 {
		c.sourcePossible = true
	}
	return c
}

func (c DeliveryClaim) PublishDeadline() time.Time {
	return c.touched.Add(deliveryLease - time.Minute)
}

func newDeliveryClaim(id, buildID string, rate *DeliveryRate) (DeliveryClaim, error) {
	if id == "" || buildID == "" {
		return DeliveryClaim{}, ErrInvalidArgument
	}
	c := DeliveryClaim{deploymentID: id, buildID: buildID, token: uuid.NewString(), touched: time.Now().UTC()}
	if rate != nil {
		if _, err := validateDeployRateInput(rate.AccountID, rate.Limit, rate.Now); err != nil {
			return DeliveryClaim{}, err
		}
		c.accountID = rate.AccountID
	}
	return c, nil
}

func (m *MemStore) BeginDelivery(ctx context.Context, id, buildID string, rate *DeliveryRate) (DeliveryClaim, error) {
	c, err := newDeliveryClaim(id, buildID, rate)
	if err != nil {
		return DeliveryClaim{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return DeliveryClaim{}, err
	}
	if _, exists := m.deployments[id]; exists {
		return DeliveryClaim{}, ErrConflict
	}
	if m.deliveryClaims == nil {
		m.deliveryClaims = make(map[string]DeliveryClaim)
	}
	old := m.deliveryClaims[id]
	if remaining := time.Until(old.touched.Add(deliveryLease)); old.token != "" && remaining > 0 {
		return DeliveryClaim{}, &DeliveryBusyError{RetryAfter: remaining}
	}
	if old.deploymentID != "" {
		// A crashed worker may already have published. Preserve its evidence
		// even when the next attempt fails before it reaches storage.
		c = c.WithSource()
		if old.token != "" {
			m.releaseDeliveryLocked(old.WithSource())
		}
	}
	if rate != nil {
		snapshot, err := m.reserveAccountDeployRateLocked(rate.AccountID, rate.Limit, 1, rate.Now.UTC())
		if err := checkDeliveryRate(snapshot, err); err != nil {
			return DeliveryClaim{}, err
		}
		c.rate = snapshot
		c.windowStart = snapshot.WindowStart
	}
	m.deliveryClaims[id] = c
	return c, nil
}

func (m *MemStore) ReleaseDelivery(_ context.Context, c DeliveryClaim) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseDeliveryLocked(c)
	return nil
}

func (m *MemStore) releaseDeliveryLocked(c DeliveryClaim) {
	if c.token == "" || m.deliveryClaims[c.deploymentID].token != c.token {
		return
	}
	if row := m.accountDeployRates[c.accountID]; row.Used > 0 && row.WindowStart.Equal(c.windowStart) {
		row.Used--
		m.accountDeployRates[c.accountID] = row
	}
	m.finishDeliveryLocked(c)
}

func (m *MemStore) finishDeliveryLocked(c DeliveryClaim) {
	if !c.sourcePossible {
		delete(m.deliveryClaims, c.deploymentID)
		return
	}
	m.deliveryClaims[c.deploymentID] = DeliveryClaim{deploymentID: c.deploymentID, buildID: c.buildID, touched: time.Now().UTC(), sourcePossible: true}
}

func (s *PgStore) BeginDelivery(ctx context.Context, id, buildID string, rate *DeliveryRate) (DeliveryClaim, error) {
	c, err := newDeliveryClaim(id, buildID, rate)
	if err != nil {
		return DeliveryClaim{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DeliveryClaim{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// A fresh insert carries our token. A conflict preserves the previous
	// token and any receipt until the deployment and rate checks succeed.
	var remaining float64
	var stale, prior bool
	err = tx.QueryRow(ctx, `INSERT INTO github_delivery_admissions AS a (deployment_id,build_id,token)
		VALUES ($1,$2,$4) ON CONFLICT (deployment_id) DO UPDATE SET build_id=a.build_id
		WHERE a.build_id=excluded.build_id
		RETURNING CASE WHEN token IS NULL OR token=$4 THEN 0 ELSE
		             extract(epoch from (touched_at + $3::interval - clock_timestamp())) END,
		          account_id IS NOT NULL, token IS DISTINCT FROM $4`, id, buildID, deliveryLease, c.token).Scan(&remaining, &stale, &prior)
	if err != nil {
		return DeliveryClaim{}, mapErr(err)
	}
	if remaining > 0 {
		return DeliveryClaim{}, &DeliveryBusyError{RetryAfter: time.Duration(remaining * float64(time.Second))}
	}
	var exists bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM deployments WHERE id=$1)`, id).Scan(&exists); err != nil {
		return DeliveryClaim{}, mapErr(err)
	}
	if exists {
		return DeliveryClaim{}, ErrConflict
	}
	if prior {
		c = c.WithSource()
	}
	if stale {
		if err = refundDeliveryTx(ctx, tx, id); err != nil {
			return DeliveryClaim{}, err
		}
	}
	if rate != nil {
		snapshot, err := reserveAccountDeployRateTx(ctx, tx, rate.AccountID, rate.Limit, 1, rate.Now.UTC())
		if err := checkDeliveryRate(snapshot, err); err != nil {
			return DeliveryClaim{}, err
		}
		c.rate = snapshot
		c.windowStart = snapshot.WindowStart
	}
	if _, err = tx.Exec(ctx, `UPDATE github_delivery_admissions SET token=$2, account_id=$3,
		window_start=$4,touched_at=clock_timestamp() WHERE deployment_id=$1`, id, c.token, nullString(c.accountID), nullTime(c.windowStart)); err != nil {
		return DeliveryClaim{}, mapErr(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return DeliveryClaim{}, mapErr(err)
	}
	return c, nil
}

// Never credit a later window if the previous one rolled over during upload.
func refundDeliveryTx(ctx context.Context, tx pgx.Tx, id string) error {
	_, err := tx.Exec(ctx, `UPDATE account_deploy_rate_limits r SET deploys_used=r.deploys_used-1,updated_at=clock_timestamp()
		FROM github_delivery_admissions a WHERE a.deployment_id=$1 AND a.account_id=r.account_id
		AND a.window_start=r.deploys_window_start AND r.deploys_used>0`, id)
	if err != nil {
		return mapErr(err)
	}
	return nil
}

func (s *PgStore) ReleaseDelivery(ctx context.Context, c DeliveryClaim) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock the token before refunding. A committed deployment has already
	// cleared it, including when the caller lost the COMMIT acknowledgement.
	var owned bool
	err = tx.QueryRow(ctx, `SELECT true FROM github_delivery_admissions WHERE deployment_id=$1 AND token=$2 FOR UPDATE`, c.deploymentID, c.token).Scan(&owned)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return mapErr(err)
	}
	if err = refundDeliveryTx(ctx, tx, c.deploymentID); err != nil {
		return err
	}
	if err = consumeDeliveryTx(ctx, tx, c.deploymentID, c); err != nil {
		return err
	}
	return mapErr(tx.Commit(ctx))
}

func consumeDeliveryTx(ctx context.Context, tx pgx.Tx, id string, c DeliveryClaim) error {
	if c.deploymentID != id {
		return ErrInvalidArgument
	}
	query := `DELETE FROM github_delivery_admissions WHERE deployment_id=$1 AND token=$2`
	if c.sourcePossible {
		query = `UPDATE github_delivery_admissions SET token=NULL, account_id=NULL, window_start=NULL,touched_at=clock_timestamp()
			WHERE deployment_id=$1 AND token=$2`
	}
	tag, err := tx.Exec(ctx, query, id, c.token)
	if err != nil {
		return mapErr(err)
	}
	if tag.RowsAffected() != 1 {
		return ErrDeliveryInProgress
	}
	return nil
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
	if err == nil || ctx.Value(deliveryClaimKey{}) == nil {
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

// A missing build is collectible only with positive evidence of an abandoned
// handoff. An accepted deployment keeps its receipt until the build commits.
func (m *MemStore) collectDeliverySource(_ context.Context, buildID string, cutoff time.Time, remove func() error) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, c := range m.deliveryClaims {
		if c.buildID != buildID {
			continue
		}
		if _, built := m.builds[buildID]; built {
			return false, nil
		}
		if d, exists := m.deployments[id]; exists && (d.BuildID != "" || (d.Status != DeployFailed && d.Status != DeployCancelled && d.Status != DeploySuperseded)) {
			return false, nil
		}
		if c.touched.After(cutoff) || c.token != "" && time.Since(c.touched) < deliveryLease {
			return false, nil
		}
		if remove != nil {
			if err := remove(); err != nil {
				return false, err
			}
			delete(m.deliveryClaims, id)
		}
		return true, nil
	}
	return false, nil
}

func (s *PgStore) collectDeliverySource(ctx context.Context, buildID string, cutoff time.Time, remove func() error) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	err = tx.QueryRow(ctx, `SELECT deployment_id FROM github_delivery_admissions a
		WHERE build_id=$1 AND touched_at <= $2 AND (token IS NULL OR touched_at <= clock_timestamp() - $3::interval)
		AND NOT EXISTS (SELECT 1 FROM builds b WHERE b.id=a.build_id)
		AND NOT EXISTS (SELECT 1 FROM deployments d WHERE d.id=a.deployment_id
		    AND (d.build_id IS NOT NULL OR d.status NOT IN ('failed','cancelled','superseded')))
		FOR UPDATE`, buildID, cutoff, deliveryLease).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, mapErr(err)
	}
	if remove == nil {
		return true, nil
	}
	if err = remove(); err != nil {
		return false, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM github_delivery_admissions WHERE deployment_id=$1`, id); err != nil {
		return false, mapErr(err)
	}
	if err = tx.Commit(ctx); err != nil {
		return false, mapErr(err)
	}
	return true, nil
}
