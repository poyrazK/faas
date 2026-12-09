package postgresrehearsal

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/api"
)

// measureMigration applies the selected migration exactly once and samples
// the runtime workload when all three auxiliary sessions are available.
func (p *TrafficPlan) measureMigration(ctx context.Context, migration *pgx.Conn, path string, apply func(context.Context) error,
	open func(context.Context, func(observer, read, write *pgx.Conn)) error,
) (api.PostgresMigrationTraffic, error) {
	result := unmeasuredTraffic(path, "traffic_unavailable")
	if migration.PgConn().TxStatus() != 'I' {
		result.Code = "migration_transaction_open"
		return result, apply(ctx)
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 12*time.Second {
		result.Code = "traffic_time_unavailable"
		return result, apply(ctx)
	}

	setup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var migrationErr error
	ran := false
	_ = open(setup, func(observer, read, write *pgx.Conn) {
		// pg_stat_activity checks visibility against the other backend's
		// login role. A migration login can start with its owner role active.
		if _, err := observer.Exec(setup, "SET ROLE NONE"); err != nil {
			result.Code = "traffic_observer_unavailable"
			return
		}
		cancel()
		ran = true
		sessions := trafficSessions{observer: observer, read: read, write: write, plan: p, path: path}
		result, migrationErr = sessions.measure(ctx, migration, apply)
	})
	if !ran {
		migrationErr = apply(ctx)
	}
	return result, migrationErr
}

type trafficSessions struct {
	observer *pgx.Conn
	read     *pgx.Conn
	write    *pgx.Conn
	plan     *TrafficPlan
	path     string
}

func (t trafficSessions) measure(ctx context.Context, migration *pgx.Conn, apply func(context.Context) error) (api.PostgresMigrationTraffic, error) {
	result := unmeasuredTraffic(t.path, "baseline_failed")
	baseline := t.samplePair(ctx, 0)
	result.Baseline = trafficPhase(baseline, time.Time{})
	if baseline[0].evidence.Status != "completed" || baseline[1].evidence.Status != "completed" {
		return result, apply(ctx)
	}
	type migrationCompletion struct {
		at  time.Time
		err error
	}
	done := make(chan migrationCompletion, 1)
	migrationPID := int32(migration.PgConn().PID())
	go func() {
		err := apply(ctx)
		done <- migrationCompletion{at: time.Now(), err: err}
	}()

	result.Code = "no_observed_overlap"
	observation, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(15 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case completion := <-done:
			return result, completion.err
		case <-observation.Done():
			return result, (<-done).err
		case <-ticker.C:
			var active bool
			err := t.observer.QueryRow(observation, `
SELECT EXISTS (SELECT FROM pg_stat_activity WHERE pid = $1 AND state = 'active')
`, migrationPID).Scan(&active)
			if err != nil {
				result.Code = "traffic_observer_unavailable"
				return result, (<-done).err
			}
			if !active {
				continue
			}
			during := t.samplePair(ctx, migrationPID)
			completion := <-done
			result.During = trafficPhase(during, completion.at)
			if result.During != nil {
				result.Outcome, result.Code = api.PostgresMigrationTrafficMeasured, ""
			}
			return result, completion.err
		}
	}
}

type trafficSample struct {
	index    int
	started  time.Time
	evidence api.PostgresMigrationTrafficSample
}

func trafficPhase(samples [2]trafficSample, migrationEnded time.Time) *api.PostgresMigrationTrafficPhase {
	phase := api.PostgresMigrationTrafficPhase{}
	for i, sample := range samples {
		if !migrationEnded.IsZero() && (sample.started.IsZero() || !sample.started.Before(migrationEnded)) {
			continue
		}
		if i == 0 {
			phase.Read = &sample.evidence
		} else {
			phase.Write = &sample.evidence
		}
	}
	if phase.Read == nil && phase.Write == nil {
		return nil
	}
	return &phase
}

func (t trafficSessions) samplePair(ctx context.Context, migrationPID int32) [2]trafficSample {
	window, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	pids := [2]int32{int32(t.read.PgConn().PID()), int32(t.write.PgConn().PID())}
	results := make(chan trafficSample, 2)
	go func() { results <- runTrafficSample(window, 0, t.read, t.plan.ReadSQL, pgx.ReadOnly) }()
	go func() { results <- runTrafficSample(window, 1, t.write, t.plan.WriteSQL, pgx.ReadWrite) }()

	var samples [2]trafficSample
	var lockWait, migrationBlock [2]bool
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	ticks := ticker.C
	for received := 0; received < len(samples); {
		select {
		case sample := <-results:
			samples[sample.index] = sample
			received++
		case <-ticks:
			var blockers [2][]int32
			err := t.observer.QueryRow(window, "SELECT pg_blocking_pids($1), pg_blocking_pids($2)", pids[0], pids[1]).
				Scan(&blockers[0], &blockers[1])
			if err != nil {
				ticks = nil
				continue
			}
			for i, ids := range blockers {
				lockWait[i] = lockWait[i] || len(ids) > 0
				migrationBlock[i] = migrationBlock[i] || migrationPID > 0 && slices.Contains(ids, migrationPID)
			}
		}
	}
	for i := range samples {
		samples[i].evidence.LockWaitObserved = lockWait[i] || samples[i].evidence.Status == "lock_timeout"
		samples[i].evidence.BlockedByMigration = migrationBlock[i]
	}
	return samples
}

func runTrafficSample(ctx context.Context, index int, conn *pgx.Conn, sql string, access pgx.TxAccessMode) trafficSample {
	sample := trafficSample{index: index, evidence: api.PostgresMigrationTrafficSample{Status: "failed"}}
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: access})
	if err != nil {
		sample.evidence.SQLState = SQLState(err)
		return sample
	}
	defer RollbackProbeTx(ctx, tx)
	budget := strconv.Itoa(api.PostgresMigrationTrafficLockBudgetMS) + "ms"
	statementTimeout := strconv.Itoa(TrafficStatementTimeoutMS) + "ms"
	if _, err := tx.Exec(ctx, "SELECT set_config('lock_timeout', $1, true), set_config('statement_timeout', $2, true)", budget, statementTimeout); err != nil {
		sample.evidence.SQLState = SQLState(err)
		return sample
	}
	sample.started = time.Now()
	_, err = tx.Exec(ctx, sql, pgx.QueryExecModeExec)
	sample.evidence.DurationMS = time.Since(sample.started).Milliseconds()
	sample.evidence.SQLState = SQLState(err)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		sample.evidence.Status = "completed"
	case sample.evidence.SQLState == pgerrcode.LockNotAvailable:
		sample.evidence.Status = "lock_unavailable"
		if errors.As(err, &pgErr) && pgErr.Message == "canceling statement due to lock timeout" {
			sample.evidence.Status = "lock_timeout"
		}
	case ctx.Err() == context.DeadlineExceeded:
		sample.evidence.Status = "statement_timeout"
	case sample.evidence.SQLState == pgerrcode.QueryCanceled:
		sample.evidence.Status = "query_canceled"
		if errors.As(err, &pgErr) && pgErr.Message == "canceling statement due to statement timeout" {
			sample.evidence.Status = "statement_timeout"
		}
	}
	return sample
}

func RollbackProbeTx(ctx context.Context, tx pgx.Tx) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = tx.Rollback(cleanup)
}
