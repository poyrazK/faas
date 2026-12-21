package s3replication

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/s3replication/workdb"
)

const (
	MaxScheduledAuditPages    = 32
	auditScheduleLeaseSeconds = int32((auditPageTimeout + time.Minute) / time.Second)
)

type auditScheduleKind string

const (
	destinationSchedule auditScheduleKind = "destination"
	sourceSchedule      auditScheduleKind = "source"
)

// ConfigureAuditSchedule sets a policy's destination audit cadence. Zero disables the schedule.
func (s Store) ConfigureAuditSchedule(ctx context.Context, policyID string, every time.Duration) error {
	return s.configureAuditSchedule(ctx, policyID, every, destinationSchedule)
}

// ConfigureSourceAuditSchedule sets a policy's source audit cadence. Zero disables the schedule.
func (s Store) ConfigureSourceAuditSchedule(ctx context.Context, policyID string, every time.Duration) error {
	return s.configureAuditSchedule(ctx, policyID, every, sourceSchedule)
}

func (s Store) configureAuditSchedule(ctx context.Context, policyID string, every time.Duration, kind auditScheduleKind) error {
	if every != 0 && (every < time.Hour || every > 30*24*time.Hour || every%time.Second != 0) {
		return errors.New("audit interval must be a whole number of seconds between 1h and 720h")
	}
	q := workdb.New()
	args := workdb.ConfigureReplicationAuditScheduleParams{PolicyID: policyID, IntervalSeconds: int32(every / time.Second)}
	var rows int64
	var err error
	if kind == sourceSchedule {
		rows, err = q.ConfigureReplicationSourceAuditSchedule(ctx, s.Pool, workdb.ConfigureReplicationSourceAuditScheduleParams(args))
	} else {
		rows, err = q.ConfigureReplicationAuditSchedule(ctx, s.Pool, args)
	}
	if err != nil {
		return fmt.Errorf("configure %s replication audit schedule: %w", kind, err)
	}
	if rows == 0 {
		return ErrPolicyUnavailable
	}
	return nil
}

type scheduledAudit interface {
	Start(ctx context.Context, policyID string) (string, error)
	RunPage(ctx context.Context, policyID, auditID string) (bool, error)
}

// RunScheduled processes a bounded batch on a due destination audit.
func (r AuditRunner) RunScheduled(ctx context.Context, policyID string, maxPages int) (int, error) {
	return runScheduledAudit(ctx, r.Store.Pool, policyID, maxPages, destinationSchedule, r)
}

// RunScheduled processes a bounded batch on a due source coverage audit after backfill.
func (r SourceAuditRunner) RunScheduled(ctx context.Context, policyID string, maxPages int) (int, error) {
	return runScheduledAudit(ctx, r.Store.Pool, policyID, maxPages, sourceSchedule, r)
}

func runScheduledAudit(ctx context.Context, db workdb.DBTX, policyID string, maxPages int,
	kind auditScheduleKind, runner scheduledAudit,
) (pages int, err error) {
	if maxPages < 1 || maxPages > MaxScheduledAuditPages {
		return 0, fmt.Errorf("scheduled audit page budget must be between 1 and %d", MaxScheduledAuditPages)
	}
	lease := auditScheduleLease{db: db, policyID: policyID, token: uuid.NewString(), kind: kind}
	err = lease.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("claim %s replication audit schedule: %w", kind, err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if releaseErr := lease.release(cleanup); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release %s replication audit schedule: %w", kind, releaseErr))
		}
	}()

	id, err := runner.Start(ctx, policyID)
	if err != nil {
		return 0, err
	}
	for pages < maxPages {
		// A refresh covers one page. Pausing the policy or disabling its
		// schedule takes effect at this boundary.
		rows, err := lease.refresh(ctx)
		if err != nil {
			return pages, fmt.Errorf("refresh %s replication audit schedule: %w", kind, err)
		}
		if rows == 0 {
			return pages, nil
		}
		done, err := runner.RunPage(ctx, policyID, id)
		if err != nil {
			return pages, err
		}
		pages++
		if done {
			break
		}
	}
	return pages, nil
}

type auditScheduleLease struct {
	db       workdb.DBTX
	policyID string
	token    string
	kind     auditScheduleKind
}

func (l auditScheduleLease) claim(ctx context.Context) error {
	q := workdb.New()
	args := workdb.ClaimScheduledReplicationAuditParams{
		PolicyID: l.policyID, Token: l.token, LeaseSeconds: auditScheduleLeaseSeconds,
	}
	if l.kind == sourceSchedule {
		_, err := q.ClaimScheduledReplicationSourceAudit(ctx, l.db, workdb.ClaimScheduledReplicationSourceAuditParams(args))
		return err
	}
	_, err := q.ClaimScheduledReplicationAudit(ctx, l.db, args)
	return err
}

func (l auditScheduleLease) refresh(ctx context.Context) (int64, error) {
	q := workdb.New()
	args := workdb.RefreshScheduledReplicationAuditLeaseParams{
		PolicyID: l.policyID, Token: l.token, LeaseSeconds: auditScheduleLeaseSeconds,
	}
	if l.kind == sourceSchedule {
		return q.RefreshScheduledReplicationSourceAuditLease(ctx, l.db, workdb.RefreshScheduledReplicationSourceAuditLeaseParams(args))
	}
	return q.RefreshScheduledReplicationAuditLease(ctx, l.db, args)
}

func (l auditScheduleLease) release(ctx context.Context) error {
	q := workdb.New()
	args := workdb.ReleaseScheduledReplicationAuditLeaseParams{PolicyID: l.policyID, Token: l.token}
	if l.kind == sourceSchedule {
		return q.ReleaseScheduledReplicationSourceAuditLease(ctx, l.db, workdb.ReleaseScheduledReplicationSourceAuditLeaseParams(args))
	}
	return q.ReleaseScheduledReplicationAuditLease(ctx, l.db, args)
}
