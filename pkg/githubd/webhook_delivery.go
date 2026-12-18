package githubd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	webhookMaxAttempts = 8
	webhookPollEvery   = 500 * time.Millisecond
	// webhookIdlePoll is the worker's poll when its store wakes it on every
	// enqueue: it only catches retries coming due, stale claims and other
	// processes' writes. Polling every 500 ms was two empty claims a second.
	webhookIdlePoll = 5 * time.Second
)

var ErrNoWebhookDelivery = errors.New("githubd: no webhook delivery due")
var ErrCheckRunNotFound = errors.New("githubd: check run not found")

// WebhookDelivery is one authenticated GitHub delivery stored before the
// HTTP request is acknowledged.
type WebhookDelivery struct {
	ReceivedAt time.Time
	DeliveryID string
	EventType  string
	Payload    []byte
	Attempts   int
	// These fields are a safe, bounded projection of the payload identity.
	// The raw payload remains in the private inbox and never crosses the
	// customer-facing activity RPC.
	InstallationID int64
	RepoFullName   string
	CommitSHA      string
	PushRef        string
}

// WebhookDeliveryRecord is the operator-safe delivery view. Payload is
// deliberately omitted because webhook bodies can contain customer metadata.
type WebhookDeliveryRecord struct {
	DeliveryID  string     `json:"delivery_id"`
	EventType   string     `json:"event_type"`
	Status      string     `json:"status"`
	Attempts    int        `json:"attempts"`
	NextAttempt time.Time  `json:"next_attempt_at"`
	LastError   string     `json:"last_error,omitempty"`
	ReceivedAt  time.Time  `json:"received_at"`
	ProcessedAt *time.Time `json:"processed_at,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// WebhookDeliveryStore is the durable inbox contract. Enqueue returns false
// for a GitHub redelivery that is already present.
type WebhookDeliveryStore interface {
	Enqueue(ctx context.Context, delivery WebhookDelivery) (bool, error)
	Claim(ctx context.Context) (WebhookDelivery, error)
	Complete(ctx context.Context, deliveryID string) error
	DeferDelivery(ctx context.Context, delivery WebhookDelivery, delay time.Duration) error
	Fail(ctx context.Context, deliveryID, message string, nextAttempt time.Time, dead bool) error
	Prune(ctx context.Context, before time.Time) error
}

// WebhookActivityRecord is the redacted app-scoped view of an inbound
// delivery. It intentionally excludes the GitHub delivery ID, payload,
// attempts, retry schedule, and worker error text.
type WebhookActivityRecord struct {
	EventType   string
	Status      string
	CommitSHA   string
	ReceivedAt  time.Time
	ProcessedAt *time.Time
	UpdatedAt   time.Time
	SkipReason  string
}

// WebhookActivityStore is the customer-safe read seam used by the activity
// projection. Account and app IDs are both required so the implementation
// can enforce tenant ownership in the SQL join.
type WebhookActivityStore interface {
	ListWebhookDeliveriesForApp(ctx context.Context, accountID, appID string, limit int) ([]WebhookActivityRecord, error)
}

// WebhookActivityRecoveryStore is the customer-safe write seam for retrying
// dead deliveries belonging to one account-owned app.
type WebhookActivityRecoveryStore interface {
	RetryWebhookDeliveriesForApp(ctx context.Context, accountID, appID string, limit int) (int, error)
}

type PGWebhookStore struct {
	pool *pgxpool.Pool
	// queued wakes this process's delivery worker when the store enqueues or
	// requeues a delivery.
	queued chan struct{}
}

func NewPGWebhookDeliveryStore(pool *pgxpool.Pool) *PGWebhookStore {
	return &PGWebhookStore{pool: pool, queued: make(chan struct{}, 1)}
}

// Queued fires after this store enqueues or requeues a delivery.
func (s *PGWebhookStore) Queued() <-chan struct{} { return s.queued }

func (s *PGWebhookStore) signalQueued() {
	select {
	case s.queued <- struct{}{}:
	default:
	}
}

func (s *PGWebhookStore) Enqueue(ctx context.Context, delivery WebhookDelivery) (bool, error) {
	count, err := sqlc.New().InsertGitHubWebhookDelivery(ctx, s.pool, sqlc.InsertGitHubWebhookDeliveryParams{
		DeliveryID: delivery.DeliveryID, EventType: delivery.EventType, Payload: delivery.Payload,
		InstallationID: pgtype.Int8{Int64: delivery.InstallationID, Valid: true},
		RepoFullName:   pgtype.Text{String: delivery.RepoFullName, Valid: delivery.RepoFullName != ""},
		CommitSha:      pgtype.Text{String: delivery.CommitSHA, Valid: delivery.CommitSHA != ""},
		PushRef:        pgtype.Text{String: delivery.PushRef, Valid: delivery.PushRef != ""},
	})
	if err != nil {
		return false, fmt.Errorf("githubd: enqueue webhook delivery: %w", err)
	}
	if count == 1 {
		s.signalQueued()
	}
	return count == 1, nil
}

func (s *PGWebhookStore) Claim(ctx context.Context) (WebhookDelivery, error) {
	var out WebhookDelivery
	err := s.pool.QueryRow(ctx, `
		with candidate as (
			select delivery_id
			from github_webhook_deliveries
			where (status = 'pending' and next_attempt_at <= now())
			   or (status = 'processing' and updated_at < now() - interval '5 minutes')
			order by next_attempt_at, received_at
			for update skip locked
			limit 1
		)
		update github_webhook_deliveries d
		set status = 'processing', attempts = attempts + 1, updated_at = now()
		from candidate c
		where d.delivery_id = c.delivery_id
		returning d.delivery_id, d.event_type, d.payload, d.attempts, d.received_at`).Scan(
		&out.DeliveryID, &out.EventType, &out.Payload, &out.Attempts, &out.ReceivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebhookDelivery{}, ErrNoWebhookDelivery
	}
	if err != nil {
		return WebhookDelivery{}, fmt.Errorf("githubd: claim webhook delivery: %w", err)
	}
	return out, nil
}

func (s *PGWebhookStore) Complete(ctx context.Context, deliveryID string) error {
	return s.CompleteSkipped(ctx, deliveryID, "")
}

// CompleteSkipped completes a delivery and records why it deployed nothing;
// an empty reason means it did its work (ADR-20261101160300, amendment 2).
func (s *PGWebhookStore) CompleteSkipped(ctx context.Context, deliveryID, reason string) error {
	_, err := s.pool.Exec(ctx, `
		update github_webhook_deliveries
		set status = 'succeeded', processed_at = now(), updated_at = now(), last_error = '', skip_reason = $2
		where delivery_id = $1`, deliveryID, reason)
	if err != nil {
		return fmt.Errorf("githubd: complete webhook delivery: %w", err)
	}
	return nil
}

// DeferDelivery returns the attempt spent waiting for a lease or hourly quota.
// Only the current claim can defer, even if an older worker finishes late.
func (s *PGWebhookStore) DeferDelivery(ctx context.Context, delivery WebhookDelivery, delay time.Duration) error {
	_, err := s.pool.Exec(ctx, `
		update github_webhook_deliveries
		set status = 'pending', attempts = attempts - 1, next_attempt_at = clock_timestamp() + $3::interval,
		    updated_at = now(), last_error = 'waiting for deployment admission'
		where delivery_id = $1 and status = 'processing' and attempts = $2`,
		delivery.DeliveryID, delivery.Attempts, delay)
	return err
}

func (s *PGWebhookStore) Fail(ctx context.Context, deliveryID, message string, nextAttempt time.Time, dead bool) error {
	status := "pending"
	if dead {
		status = "dead"
	}
	_, err := s.pool.Exec(ctx, `
		update github_webhook_deliveries
		set status = $2, next_attempt_at = $3, last_error = left($4, 2048),
		    processed_at = case when $2 = 'dead' then now() else null end,
		    updated_at = now()
		where delivery_id = $1`, deliveryID, status, nextAttempt, message)
	if err != nil {
		return fmt.Errorf("githubd: fail webhook delivery: %w", err)
	}
	return nil
}

// Prune deletes succeeded deliveries processed before before and dead ones
// last touched before it. A dead delivery can be retried until then; kept
// for ever, stale dead rows held FaasGithubWebhookDeliveryDead firing and
// hid new failures behind it.
func (s *PGWebhookStore) Prune(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `
		delete from github_webhook_deliveries
		where (status = 'succeeded' and processed_at < $1)
		   or (status = 'dead' and updated_at < $1)`, before)
	if err != nil {
		return fmt.Errorf("githubd: prune webhook deliveries: %w", err)
	}
	return nil
}

// ListWebhookDeliveriesForApp returns only deliveries whose safe identity
// matches the app's current account-scoped GitHub binding. Historical rows
// without correlation metadata remain private rather than being guessed into
// a tenant's activity feed.
func (s *PGWebhookStore) ListWebhookDeliveriesForApp(ctx context.Context, accountID, appID string, limit int) ([]WebhookActivityRecord, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.pool.Query(ctx, `
		select d.event_type, case when t.status='succeeded' then 'succeeded' else d.status end, coalesce(d.commit_sha, ''),
         d.received_at, d.processed_at, greatest(d.updated_at,t.updated_at), coalesce(t.skip_reason,'')
		from github_webhook_deliveries d
		join apps a on a.id = $2 and a.account_id = $1
 left join github_delivery_targets t on t.delivery_id=d.delivery_id and t.account_id=a.account_id
		where d.installation_id = a.github_install_id
		  and d.repo_full_name = a.github_repo_full_name
		order by d.received_at desc
		limit $3`, accountID, appID, limit)
	if err != nil {
		return nil, fmt.Errorf("githubd: list app webhook activity: %w", err)
	}
	defer rows.Close()
	out := make([]WebhookActivityRecord, 0)
	for rows.Next() {
		var record WebhookActivityRecord
		if err := rows.Scan(&record.EventType, &record.Status, &record.CommitSHA,
			&record.ReceivedAt, &record.ProcessedAt, &record.UpdatedAt, &record.SkipReason); err != nil {
			return nil, fmt.Errorf("githubd: scan app webhook activity: %w", err)
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

func (s *PGWebhookStore) ListWebhookDeliveries(ctx context.Context, status string, limit int) ([]WebhookDeliveryRecord, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if status != "" && status != "pending" && status != "processing" && status != "succeeded" && status != "dead" {
		return nil, fmt.Errorf("githubd: invalid webhook delivery status %q", status)
	}
	rows, err := s.pool.Query(ctx, `
		select delivery_id, event_type, status, attempts, next_attempt_at,
		       last_error, received_at, processed_at, updated_at
		from github_webhook_deliveries
		where ($1 = '' or status = $1)
		order by received_at desc
		limit $2`, status, limit)
	if err != nil {
		return nil, fmt.Errorf("githubd: list webhook deliveries: %w", err)
	}
	defer rows.Close()
	out := make([]WebhookDeliveryRecord, 0)
	for rows.Next() {
		var record WebhookDeliveryRecord
		if err := rows.Scan(&record.DeliveryID, &record.EventType, &record.Status,
			&record.Attempts, &record.NextAttempt, &record.LastError,
			&record.ReceivedAt, &record.ProcessedAt, &record.UpdatedAt); err != nil {
			return nil, fmt.Errorf("githubd: scan webhook delivery: %w", err)
		}
		out = append(out, record)
	}
	return out, rows.Err()
}

// RetryWebhookDelivery moves one dead delivery back to the pending queue.
// The operation is a CAS so an active or already-retried delivery is untouched.
func (s *PGWebhookStore) RetryWebhookDelivery(ctx context.Context, deliveryID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		update github_webhook_deliveries
		set status = 'pending', attempts = 0, next_attempt_at = now(),
		    last_error = '', skip_reason = '', processed_at = null, updated_at = now()
		where delivery_id = $1 and status = 'dead'`, deliveryID)
	if err != nil {
		return false, fmt.Errorf("githubd: retry webhook delivery: %w", err)
	}
	if tag.RowsAffected() == 1 {
		s.signalQueued()
	}
	return tag.RowsAffected() == 1, nil
}

// RetryWebhookDeliveriesForApp requeues a bounded set of recent dead
// deliveries whose installation and repository still match the app's
// account-scoped binding. The CTE selects before the update so the limit is
// deterministic and the update remains a single atomic operation.
func (s *PGWebhookStore) RetryWebhookDeliveriesForApp(ctx context.Context, accountID, appID string, limit int) (int, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	tag, err := s.pool.Exec(ctx, `
		with targets as (
			select d.delivery_id
			from github_webhook_deliveries d
			join apps a on a.id = $2 and a.account_id = $1
			where d.status = 'dead'
			  and d.installation_id = a.github_install_id
			  and d.repo_full_name = a.github_repo_full_name
			order by d.updated_at desc
			limit $3
		)
		update github_webhook_deliveries d
		set status = 'pending', attempts = 0, next_attempt_at = now(),
		    last_error = '', skip_reason = '', processed_at = null, updated_at = now()
		from targets
		where d.delivery_id = targets.delivery_id`, accountID, appID, limit)
	if err != nil {
		return 0, fmt.Errorf("githubd: retry app webhook deliveries: %w", err)
	}
	if tag.RowsAffected() > 0 {
		s.signalQueued()
	}
	return int(tag.RowsAffected()), nil
}

// PGCheckRunStore can use a pool or a transaction that serializes publishing
// a check run and recording its provider identity.
type PGCheckRunStore struct {
	db interface {
		QueryRow(context.Context, string, ...any) pgx.Row
		Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	}
}

func NewPGCheckRunStore(tx pgx.Tx) PGCheckRunStore { return PGCheckRunStore{db: tx} }

func (s *PGWebhookStore) CheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string) (int64, error) {
	return (PGCheckRunStore{db: s.pool}).CheckRunID(ctx, repoFullName, commitSHA, checkName)
}

func (s *PGWebhookStore) SaveCheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string, id int64) error {
	return (PGCheckRunStore{db: s.pool}).SaveCheckRunID(ctx, repoFullName, commitSHA, checkName, id)
}

func (s PGCheckRunStore) CheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string) (int64, error) {
	var id int64
	err := s.db.QueryRow(ctx, `
		select check_run_id from github_check_runs
		where repo_full_name = $1 and commit_sha = $2 and check_name = $3`,
		repoFullName, commitSHA, checkName).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrCheckRunNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("githubd: load check run id: %w", err)
	}
	return id, nil
}

func (s PGCheckRunStore) SaveCheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string, id int64) error {
	_, err := s.db.Exec(ctx, `
		insert into github_check_runs (repo_full_name, commit_sha, check_name, check_run_id)
		values ($1, $2, $3, $4)
		on conflict (repo_full_name, commit_sha, check_name) do update
		set check_run_id = excluded.check_run_id, updated_at = now()`,
		repoFullName, commitSHA, checkName, id)
	if err != nil {
		return fmt.Errorf("githubd: save check run id: %w", err)
	}
	return nil
}

func (s *PGWebhookStore) GitHubDeploymentID(ctx context.Context, deploymentID string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		select github_deployment_id from github_deployments
		where deployment_id = $1`, deploymentID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrGitHubDeploymentNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("githubd: load github deployment id: %w", err)
	}
	return id, nil
}

func (s *PGWebhookStore) SaveGitHubDeploymentID(ctx context.Context, deploymentID string, githubDeploymentID int64) error {
	if deploymentID == "" || githubDeploymentID <= 0 {
		return fmt.Errorf("githubd: deployment ids must be non-empty and positive")
	}
	_, err := s.pool.Exec(ctx, `
		insert into github_deployments (deployment_id, github_deployment_id)
		values ($1, $2)
		on conflict (deployment_id) do update
		set github_deployment_id = excluded.github_deployment_id, updated_at = now()`,
		deploymentID, githubDeploymentID)
	if err != nil {
		return fmt.Errorf("githubd: save github deployment id: %w", err)
	}
	return nil
}

// RunWebhookDeliveryWorker drains authenticated deliveries until ctx is
// cancelled. Business errors are retried with bounded exponential backoff;
// ignored/unbound/rejected events are successful deliveries and are retained
// for idempotency until the retention prune.
func RunWebhookDeliveryWorker(ctx context.Context, store WebhookDeliveryStore, service *Service, log *slog.Logger) {
	if store == nil || service == nil {
		return
	}
	if log == nil {
		log = slog.Default()
	}
	// A store that wakes the worker on enqueue needs only a slow poll.
	var queued <-chan struct{}
	poll := webhookPollEvery
	if waker, ok := store.(interface{ Queued() <-chan struct{} }); ok {
		queued, poll = waker.Queued(), webhookIdlePoll
	}
	ticker := time.NewTicker(poll)
	defer ticker.Stop()
	prune := time.NewTicker(6 * time.Hour)
	defer prune.Stop()

	for {
		for {
			delivery, err := store.Claim(ctx)
			if errors.Is(err, ErrNoWebhookDelivery) {
				break
			}
			if err != nil {
				log.Error("githubd: claim webhook delivery", "err", err)
				break
			}
			dispatchErr := service.HandleWebhookDelivery(ctx, delivery)
			if dispatchErr == nil || IsNoBinding(dispatchErr) || IsIgnored(dispatchErr) || IsSkipDeploy(dispatchErr) || isReleaseTagRejected(dispatchErr) {
				if err := completeWebhookDelivery(ctx, store, delivery.DeliveryID, SkipReason(dispatchErr)); err != nil {
					log.Error("githubd: complete webhook delivery", "delivery_id", delivery.DeliveryID, "err", err)
				}
				continue
			}
			if delay := githubdgrpc.DeliveryRetryDelay(dispatchErr); delay > 0 {
				if err := store.DeferDelivery(ctx, delivery, delay); err != nil {
					log.Error("githubd: defer webhook admission", "delivery_id", delivery.DeliveryID, "err", err)
				}
				continue
			}
			// A payload that cannot be decoded or routed fails identically on
			// every attempt; dead-letter it now so the alert fires at once.
			dead := delivery.Attempts >= webhookMaxAttempts || errors.Is(dispatchErr, errUnprocessableWebhook)
			delay := time.Second << min(delivery.Attempts, 8)
			if delay > 5*time.Minute {
				delay = 5 * time.Minute
			}
			if err := store.Fail(ctx, delivery.DeliveryID, dispatchErr.Error(), time.Now().Add(delay), dead); err != nil {
				log.Error("githubd: reschedule webhook delivery", "delivery_id", delivery.DeliveryID, "err", err)
			}
			log.Warn("githubd: webhook delivery failed", "delivery_id", delivery.DeliveryID,
				"event", delivery.EventType, "attempt", delivery.Attempts, "dead", dead, "err", dispatchErr)
			if dead {
				service.ReportUndeliverablePullRequest(ctx, delivery)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-queued:
		case <-ticker.C:
		case <-prune.C:
			if err := store.Prune(ctx, time.Now().Add(-7*24*time.Hour)); err != nil {
				log.Warn("githubd: prune webhook deliveries", "err", err)
			}
		}
	}
}

// webhookSkipCompleter is the optional store method that records why a
// completed delivery deployed nothing.
type webhookSkipCompleter interface {
	CompleteSkipped(ctx context.Context, deliveryID, reason string) error
}

func completeWebhookDelivery(ctx context.Context, store WebhookDeliveryStore, deliveryID, reason string) error {
	if skipper, ok := store.(webhookSkipCompleter); ok {
		return skipper.CompleteSkipped(ctx, deliveryID, reason)
	}
	return store.Complete(ctx, deliveryID)
}

// DeliveryTargetStore keeps account-specific outcomes out of the shared inbox.
type DeliveryTargetStore interface {
	RecordDeliveryTarget(context.Context, string, string, bool, string) error
}

func (s *PGWebhookStore) RecordDeliveryTarget(ctx context.Context, deliveryID, accountID string, success bool, reason string) error {
	var account pgtype.UUID
	if err := account.Scan(accountID); err != nil {
		return err
	}
	status := "pending"
	if success {
		status = "succeeded"
	}
	return sqlc.New().RecordGitHubDeliveryTarget(ctx, s.pool, sqlc.RecordGitHubDeliveryTargetParams{DeliveryID: deliveryID, AccountID: account, Status: status, SkipReason: reason})
}
