// adr: 20261223120000
package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrDevSourceMissing is a dev run of working files that are not stored.
var ErrDevSourceMissing = errors.New("agents: the working files are not uploaded")

// RunSource is an archive of local working files a dev run starts with. It
// reaches the VM as a checkout does.
type RunSource struct {
	SHA256 string
	Bytes  int64
}

// DevSourceRemover deletes the stored archive of an account's working files.
type DevSourceRemover func(ctx context.Context, accountID, sha256 string) error

// AdmitDevRun admits a run of an agent that is declared but not deployed
// (ADR-20261223120000 §7). Its version belongs to a hidden agent of the same
// name in state dev, which no listing, trigger, release or other run can
// name, so the deployed agent and its history are not touched. The same
// content reuses the version of an earlier dev run.
func (s *Store) AdmitDevRun(ctx context.Context, a Admission, target DeployTarget, declared DeployedAgent) (Run, error) {
	var id string
	err := s.locked(ctx, a.AccountID, func(tx pgx.Tx) error {
		if target.AppID == "" {
			// Buckets are looked up in the app that manages the agent.
			released, err := s.activeAgent(ctx, tx, a.AccountID, declared.Name)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			target.AppID = released.AppID
		}
		// A dev run tries the agent once (ADR-20261224162000).
		declared.Spec.Fanout = nil
		if err := s.resolveNames(ctx, tx, target, &declared); err != nil {
			return err
		}
		row, err := s.q.UpsertDevAgent(ctx, tx, sqlc.UpsertDevAgentParams{AccountID: a.AccountID, Name: declared.Name})
		if err != nil {
			return fmt.Errorf("upsert dev agent: %w", err)
		}
		agent := agentFrom(sqlc.GetActiveAgentRow(row))
		number, err := s.deployedVersion(ctx, tx, a.AccountID, agent, declared.Spec)
		if err != nil {
			return err
		}
		if err := s.useDevSource(ctx, tx, &a); err != nil {
			return err
		}
		id, err = s.admitVersion(ctx, tx, a, agent.ID, number, Offer{})
		return err
	})
	if err != nil {
		return Run{}, err
	}
	return s.Run(ctx, a.AccountID, id)
}

// useDevSource takes the size of the run's working files and keeps them for
// another retention period.
func (s *Store) useDevSource(ctx context.Context, tx pgx.Tx, a *Admission) error {
	if a.Source == nil {
		return nil
	}
	size, err := s.q.UseAgentDevSource(ctx, tx, sqlc.UseAgentDevSourceParams{AccountID: a.AccountID, Sha256: a.Source.SHA256})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrDevSourceMissing
	}
	if err != nil {
		return fmt.Errorf("use dev source: %w", err)
	}
	a.Source = &RunSource{SHA256: a.Source.SHA256, Bytes: size}
	return nil
}

// ReserveDevSource records an upload of working files before its archive is
// stored, so the sweep cannot remove an archive that has no record yet.
// ready reports that the archive is stored already.
func (s *Store) ReserveDevSource(ctx context.Context, accountID string, source RunSource, quota int64) (ready bool, err error) {
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		ready, err = s.q.ReserveAgentDevSource(ctx, tx, sqlc.ReserveAgentDevSourceParams{AccountID: accountID, Sha256: source.SHA256, Bytes: source.Bytes})
		if err != nil {
			return fmt.Errorf("reserve dev source: %w", err)
		}
		used, err := s.q.AgentDevSourceBytes(ctx, tx, accountID)
		if err != nil {
			return fmt.Errorf("sum dev sources: %w", err)
		}
		if used > quota {
			return &LimitError{Limit: "AgentDevSourceBytesPerAccount", Max: int(quota), Observed: int(used)}
		}
		return nil
	})
	return ready, err
}

// CompleteDevSource makes stored working files usable by dev runs.
func (s *Store) CompleteDevSource(ctx context.Context, accountID, sha256 string) error {
	n, err := s.q.CompleteAgentDevSource(ctx, s.pool, sqlc.CompleteAgentDevSourceParams{AccountID: accountID, Sha256: sha256})
	if err != nil {
		return fmt.Errorf("complete dev source: %w", err)
	}
	if n == 0 {
		return ErrDevSourceMissing
	}
	return nil
}

// SweepDevSources removes up to limit archives, least recently used first,
// that were last used before cutoff and that no unfinished run needs; of one
// account when accountID is set. Each archive is deleted while its row is
// locked, so an upload of the same files waits and stores them again, and in
// a transaction of its own, so a failure never restores a removed one's row.
func (s *Store) SweepDevSources(ctx context.Context, accountID string, cutoff time.Time, limit int, remove DevSourceRemover) (int, error) {
	for removed := 0; removed < limit; removed++ {
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			old, err := s.q.IdleAgentDevSource(ctx, tx, sqlc.IdleAgentDevSourceParams{AccountID: optText(accountID),
				UnusedSince: pgtype.Timestamptz{Time: cutoff, Valid: true}})
			if err != nil {
				return err
			}
			if err := s.q.DeleteAgentDevSource(ctx, tx, sqlc.DeleteAgentDevSourceParams(old)); err != nil {
				return err
			}
			return remove(ctx, old.AccountID, old.Sha256)
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return removed, nil
		}
		if err != nil {
			return removed, fmt.Errorf("remove dev source: %w", err)
		}
	}
	return limit, nil
}

// RunInputUntrusted reports whether a run started with text an outsider may
// have written, so that its replay does too.
func (s *Store) RunInputUntrusted(ctx context.Context, accountID, id string) (bool, error) {
	if !isUUID(id) {
		return false, ErrNotFound
	}
	untrusted, err := s.q.AgentRunInputUntrusted(ctx, s.pool, sqlc.AgentRunInputUntrustedParams{RunID: id, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("read the run's input origin: %w", err)
	}
	return untrusted, nil
}
