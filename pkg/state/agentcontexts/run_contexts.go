package agentcontexts

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// Run contexts (ADR-20261027090019 §3, rollout step 4). apid records the
// context a run names when it admits the run. agentd pins the version the
// run's VM gets when it starts the run: the version the run asked for, or
// the context's newest ready one. A run queued again keeps its pin, so
// every attempt sees the same tree.

// ErrRunContextUnavailable: the run's context has no usable version. The
// run can never start as asked.
var ErrRunContextUnavailable = errors.New("agentcontexts: the run's context has no ready version")

// RunImages are the images of the version a run is pinned to. DepsKey is
// empty when the context has no deps source.
type RunImages struct {
	Version int
	SrcKey  string
	DepsKey string
	// PkgKey is the package image mounted at /context; empty: none.
	PkgKey string
}

// PinRunContext pins the run to a ready version of its context, or returns
// the pin it already has.
func (s *Store) PinRunContext(ctx context.Context, accountID, runID string) (RunImages, error) {
	acct, err := id(accountID)
	if err != nil {
		return RunImages{}, err
	}
	run, err := id(runID)
	if err != nil {
		return RunImages{}, err
	}
	var out RunImages
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		row, err := s.q.RunContext(ctx, tx, sqlc.RunContextParams{RunID: run, AccountID: acct})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: the run names no context", ErrRunContextUnavailable)
		}
		if err != nil {
			return fmt.Errorf("read run context: %w", err)
		}
		var v sqlc.AgentContextVersion
		switch {
		case row.VersionID.Valid:
			v, err = s.q.ContextVersionByID(ctx, tx, row.VersionID)
		case row.RequestedVersion.Valid:
			v, err = s.q.ContextVersionByNumber(ctx, tx, sqlc.ContextVersionByNumberParams{ContextID: row.ContextID, Version: row.RequestedVersion.Int32})
		default:
			v, err = s.q.NewestReadyContextVersion(ctx, tx, row.ContextID)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRunContextUnavailable
		}
		if err != nil {
			return fmt.Errorf("read context version: %w", err)
		}
		if v.Status != "ready" || v.SrcImageKey == "" {
			return fmt.Errorf("%w: version %d is %s", ErrRunContextUnavailable, v.Version, v.Status)
		}
		if !row.VersionID.Valid {
			if err := s.q.PinRunContext(ctx, tx, sqlc.PinRunContextParams{RunID: run, VersionID: v.ID}); err != nil {
				return fmt.Errorf("pin run context: %w", err)
			}
		}
		out = RunImages{Version: int(v.Version), SrcKey: v.SrcImageKey, DepsKey: v.DepsImageKey, PkgKey: v.PkgImageKey}
		return nil
	})
	return out, err
}
