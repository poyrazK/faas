package agentcontexts

// Replay evaluations and package canaries (ADR-20261218233807 §7.1–7.2).
// apid records an evaluation; outboundd replays and judges it (see
// pkg/outbound). A canary sends a share of new context runs to a candidate
// version and apid rolls it back when its runs do worse than live's.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrEvaluationsLimit means the account started
	// api.AgentContextEvaluationsPerDay evaluations in the last 24 hours.
	ErrEvaluationsLimit = errors.New("agentcontexts: evaluation limit reached")
	// ErrJudgeUnavailable means judge_integration names no AI integration
	// of the account.
	ErrJudgeUnavailable = errors.New("agentcontexts: judge_integration is not an AI integration of the account")
	// ErrCandidateIsLive means the candidate version is the live one.
	ErrCandidateIsLive = errors.New("agentcontexts: the candidate version is live")
)

// candidate finds a package with a live version and the candidate version
// a request names, by number or by a ready or promoted proposal. The
// candidate must exist, differ from live and be small enough to inject.
func (s *Store) candidate(ctx context.Context, accountID, name string, version int, proposal string) (sqlc.AgentContextPackage, int, error) {
	acct, err := id(accountID)
	if err != nil {
		return sqlc.AgentContextPackage{}, 0, err
	}
	pkg, err := s.q.PackageByName(ctx, s.pool, sqlc.PackageByNameParams{AccountID: acct, Name: name})
	if err != nil {
		return pkg, 0, notFound(err)
	}
	if !pkg.LiveVersion.Valid {
		return pkg, 0, ErrNotFound
	}
	if proposal != "" {
		pid, err := id(proposal)
		if err != nil {
			return pkg, 0, ErrNotFound
		}
		v, err := s.q.ProposalVersion(ctx, s.pool, sqlc.ProposalVersionParams{ID: pid, PackageID: pkg.ID})
		if err != nil || !v.Valid {
			return pkg, 0, notFound(err)
		}
		version = int(v.Int32)
	}
	if version == int(pkg.LiveVersion.Int32) {
		return pkg, 0, ErrCandidateIsLive
	}
	if _, _, err := s.Pinned(ctx, accountID, name, version); err != nil {
		return pkg, 0, err
	}
	return pkg, version, nil
}

// CreateEvaluation records a replay evaluation of a candidate against the
// live version; outboundd runs it.
func (s *Store) CreateEvaluation(ctx context.Context, accountID, name string, req api.AgentContextEvaluationRequest) (api.AgentContextEvaluation, error) {
	return s.createEvaluation(ctx, accountID, name, req, api.AgentContextEvaluationsPerDay, nil)
}

// createEvaluation is CreateEvaluation while the account started fewer than
// limit evaluations in 24 hours; then, if set, runs in its transaction.
func (s *Store) createEvaluation(ctx context.Context, accountID, name string, req api.AgentContextEvaluationRequest, limit int,
	then func(pgx.Tx, sqlc.AgentContextEvaluation) error) (api.AgentContextEvaluation, error) {
	if !req.Valid() {
		return api.AgentContextEvaluation{}, invalid("", "name version or proposal, judge_integration and judge_model; "+
			"sample_size 1 to %d, max_loss_rate 0 to 100", api.AgentContextEvaluationSampleMax)
	}
	req = req.Normalized()
	pkg, version, err := s.candidate(ctx, accountID, name, req.Version, req.Proposal)
	if err != nil {
		return api.AgentContextEvaluation{}, err
	}
	judge, err := id(req.JudgeIntegration)
	if err != nil {
		return api.AgentContextEvaluation{}, ErrJudgeUnavailable
	}
	var out api.AgentContextEvaluation
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		ok, err := s.q.IntegrationIsAI(ctx, tx, sqlc.IntegrationIsAIParams{ID: judge, AccountID: acct})
		if err != nil {
			return err
		}
		if !ok {
			return ErrJudgeUnavailable
		}
		n, err := s.q.CountEvaluationsSince(ctx, tx, sqlc.CountEvaluationsSinceParams{AccountID: acct,
			Since: pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}})
		if err != nil {
			return err
		}
		if int(n) >= limit {
			return ErrEvaluationsLimit
		}
		row, err := s.q.InsertEvaluation(ctx, tx, sqlc.InsertEvaluationParams{AccountID: acct, PackageID: pkg.ID,
			BaseVersion: pkg.LiveVersion.Int32, CandidateVersion: int32(version), JudgeIntegrationID: judge, JudgeModel: req.JudgeModel,
			SampleSize: int32(*req.SampleSize), MaxLossRate: int32(*req.MaxLossRate)})
		if err != nil {
			return err
		}
		out = evaluationView(row, name)
		if then != nil {
			return then(tx, row)
		}
		return nil
	})
	return out, err
}

func evaluationView(e sqlc.AgentContextEvaluation, name string) api.AgentContextEvaluation {
	out := api.AgentContextEvaluation{ID: idString(e.ID), Package: name, BaseVersion: int(e.BaseVersion),
		CandidateVersion: int(e.CandidateVersion), JudgeIntegration: idString(e.JudgeIntegrationID), JudgeModel: e.JudgeModel,
		SampleSize: int(e.SampleSize), MaxLossRate: int(e.MaxLossRate), State: e.State, Wins: int(e.Wins), Ties: int(e.Ties),
		Losses: int(e.Losses), CandidateErrors: int(e.CandidateErrors), JudgeErrors: int(e.JudgeErrors), Skipped: int(e.Skipped),
		ErrorCode: e.ErrorCode, CreatedAt: e.CreatedAt.Time}
	if e.Pass.Valid {
		pass := e.Pass.Bool
		out.Pass = &pass
	}
	if e.FinishedAt.Valid {
		at := e.FinishedAt.Time
		out.FinishedAt = &at
	}
	return out
}

// ListEvaluations lists a package's evaluations, newest first.
func (s *Store) ListEvaluations(ctx context.Context, accountID, name string) ([]api.AgentContextEvaluation, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	pkgID := p.ID
	rows, err := s.q.ListEvaluations(ctx, s.pool, sqlc.ListEvaluationsParams{PackageID: pkgID, Lim: api.AgentContextEvaluationsListMax})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextEvaluation, 0, len(rows))
	for _, r := range rows {
		out = append(out, evaluationView(r, name))
	}
	return out, nil
}

// Evaluation returns one evaluation with its items.
func (s *Store) Evaluation(ctx context.Context, accountID, name, evaluationID string) (api.AgentContextEvaluation, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextEvaluation{}, err
	}
	pkgID := p.ID
	eid, err := id(evaluationID)
	if err != nil {
		return api.AgentContextEvaluation{}, ErrNotFound
	}
	row, err := s.q.GetEvaluation(ctx, s.pool, sqlc.GetEvaluationParams{ID: eid, PackageID: pkgID})
	if err != nil {
		return api.AgentContextEvaluation{}, notFound(err)
	}
	out := evaluationView(row, name)
	items, err := s.q.EvaluationItems(ctx, s.pool, eid)
	if err != nil {
		return out, err
	}
	for _, it := range items {
		out.Items = append(out.Items, api.AgentContextEvaluationItem{RunKey: it.RunKey, Turn: int(it.Turn), Verdict: it.Verdict,
			CandidateStatus: int(it.CandidateStatus), BaseCostMillicents: it.BaseCostMillicents,
			CandidateCostMillicents: it.CandidateCostMillicents})
	}
	return out, nil
}

// SweepEvaluations removes finished evaluations older than
// api.AgentContextEvaluationRetentionDays, at most batch of them, and as
// many requests for fixes.
func (s *Store) SweepEvaluations(ctx context.Context, now time.Time, batch int) (int64, error) {
	cutoff := pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextEvaluationRetentionDays), Valid: true}
	n, err := s.q.SweepEvaluations(ctx, s.pool, sqlc.SweepEvaluationsParams{Cutoff: cutoff, Batch: int32(batch)})
	if err != nil {
		return n, err
	}
	m, err := s.q.SweepSuggestions(ctx, s.pool, sqlc.SweepSuggestionsParams{Cutoff: cutoff, Batch: int32(batch)})
	return max(n, m), err
}

// endCanaryIfMoved ends a package's active canary when its live version is
// about to change, so the canary never compares against a version that is
// no longer live.
func (s *Store) endCanaryIfMoved(ctx context.Context, tx pgx.Tx, p sqlc.AgentContextPackage, live pgtype.Int4) error {
	if p.LiveVersion == live {
		return nil
	}
	return s.q.EndCanaries(ctx, tx, sqlc.EndCanariesParams{PackageID: p.ID, State: api.AgentContextCanaryEnded})
}

// PutCanary starts a canary of a candidate version, replacing the package's
// active canary and its counts.
func (s *Store) PutCanary(ctx context.Context, accountID, name string, req api.PutAgentContextCanaryRequest) (api.AgentContextCanary, error) {
	if !req.Valid() {
		return api.AgentContextCanary{}, invalid("", "version must be a version number and percent 1 to %d; "+
			"see the docs for the thresholds' ranges", api.AgentContextCanaryPercentMax)
	}
	req = req.Normalized()
	pkg, version, err := s.candidate(ctx, accountID, name, req.Version, "")
	if err != nil {
		return api.AgentContextCanary{}, err
	}
	var out api.AgentContextCanary
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		cur, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		if !cur.LiveVersion.Valid || int(cur.LiveVersion.Int32) == version {
			return ErrCandidateIsLive
		}
		if err := s.q.EndCanaries(ctx, tx, sqlc.EndCanariesParams{PackageID: pkg.ID, State: api.AgentContextCanaryStopped}); err != nil {
			return err
		}
		row, err := s.q.InsertCanary(ctx, tx, sqlc.InsertCanaryParams{AccountID: acct, PackageID: pkg.ID,
			BaseVersion: cur.LiveVersion.Int32, Version: int32(version), Percent: int32(req.Percent),
			MaxSuccessRateDrop: int32(*req.MaxSuccessRateDrop), MaxTokensIncreasePercent: int32(*req.MaxTokensIncreasePercent),
			MaxCostIncreasePercent: int32(*req.MaxCostIncreasePercent), MinRuns: int32(*req.MinRuns),
			MinRunsWithOutcome: int32(*req.MinRunsWithOutcome)})
		out = canaryView(row, name)
		return err
	})
	return out, err
}

func canaryView(c sqlc.AgentContextCanary, name string) api.AgentContextCanary {
	out := api.AgentContextCanary{Package: name, BaseVersion: int(c.BaseVersion), Version: int(c.Version), Percent: int(c.Percent),
		MaxSuccessRateDrop: int(c.MaxSuccessRateDrop), MaxTokensIncreasePercent: int(c.MaxTokensIncreasePercent),
		MaxCostIncreasePercent: int(c.MaxCostIncreasePercent), MinRuns: int(c.MinRuns), MinRunsWithOutcome: int(c.MinRunsWithOutcome),
		State: c.State, Reason: c.Reason, StartedAt: c.StartedAt.Time, OutcomesMissing: true}
	if c.DecidedAt.Valid {
		at := c.DecidedAt.Time
		out.DecidedAt = &at
	}
	return out
}

func canaryThresholds(c sqlc.AgentContextCanary) agentcontext.CanaryThresholds {
	return agentcontext.CanaryThresholds{MaxSuccessRateDrop: int(c.MaxSuccessRateDrop),
		MaxTokensIncreasePercent: int(c.MaxTokensIncreasePercent), MaxCostIncreasePercent: int(c.MaxCostIncreasePercent),
		MinRuns: int(c.MinRuns), MinRunsWithOutcome: int(c.MinRunsWithOutcome)}
}

// arms reads both arms' runs since the canary started.
func (s *Store) arms(ctx context.Context, c sqlc.AgentContextCanary) (live, candidate agentcontext.CanaryArmStats, err error) {
	rows, err := s.q.CanaryArms(ctx, s.pool, sqlc.CanaryArmsParams{AccountID: c.AccountID, PackageID: c.PackageID,
		BaseVersion: c.BaseVersion, Version: c.Version, Since: c.StartedAt})
	if err != nil {
		return live, candidate, err
	}
	for _, r := range rows {
		arm := agentcontext.CanaryArmStats{Runs: r.Runs, RunsWithOutcome: r.RunsWithOutcome, Successes: r.Successes,
			Tokens: r.Tokens, CostMillicents: r.CostMillicents}
		if r.Version == c.Version {
			candidate = arm
		} else {
			live = arm
		}
	}
	return live, candidate, nil
}

func armView(version int32, a agentcontext.CanaryArmStats) *api.AgentContextCanaryArm {
	out := &api.AgentContextCanaryArm{Version: int(version), Runs: a.Runs, RunsWithOutcome: a.RunsWithOutcome, Successes: a.Successes}
	if a.RunsWithOutcome > 0 {
		rate := float64(a.Successes) / float64(a.RunsWithOutcome)
		out.SuccessRate = &rate
	}
	if a.Runs > 0 {
		tokens, cost := a.Tokens/a.Runs, a.CostMillicents/a.Runs
		out.TokensPerRun, out.CostPerRunMillicents = &tokens, &cost
	}
	return out
}

// Canary returns the package's latest canary with both arms' runs.
func (s *Store) Canary(ctx context.Context, accountID, name string) (api.AgentContextCanary, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextCanary{}, err
	}
	pkgID := p.ID
	row, err := s.q.LatestCanary(ctx, s.pool, pkgID)
	if err != nil {
		return api.AgentContextCanary{}, notFound(err)
	}
	out := canaryView(row, name)
	live, candidate, err := s.arms(ctx, row)
	if err != nil {
		return out, err
	}
	_, out.OutcomesMissing = agentcontext.JudgeCanary(live, candidate, canaryThresholds(row))
	out.Live, out.Candidate = armView(row.BaseVersion, live), armView(row.Version, candidate)
	return out, nil
}

// StopCanary ends the package's active canary; new runs all get live.
func (s *Store) StopCanary(ctx context.Context, accountID, name string) (api.AgentContextCanary, error) {
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		p, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		row, err := s.q.LatestCanary(ctx, tx, p.ID)
		if err != nil {
			return notFound(err)
		}
		if row.State != api.AgentContextCanaryActive {
			return ErrNotFound
		}
		return s.q.EndCanaries(ctx, tx, sqlc.EndCanariesParams{PackageID: p.ID, State: api.AgentContextCanaryStopped})
	})
	if err != nil {
		return api.AgentContextCanary{}, err
	}
	return s.Canary(ctx, accountID, name)
}

// JudgeCanaries judges up to limit active canaries and rolls back those
// whose candidate does worse than live. It returns how many it rolled back.
func (s *Store) JudgeCanaries(ctx context.Context, limit int) (int, error) {
	rows, err := s.q.ActiveCanaries(ctx, s.pool, int32(limit))
	if err != nil {
		return 0, err
	}
	rolled := 0
	for _, c := range rows {
		live, candidate, err := s.arms(ctx, c)
		if err != nil {
			return rolled, err
		}
		reason, _ := agentcontext.JudgeCanary(live, candidate, canaryThresholds(c))
		if reason == "" {
			continue
		}
		n, err := s.q.RollBackCanary(ctx, s.pool, sqlc.RollBackCanaryParams{ID: c.ID, Reason: reason})
		if err != nil {
			return rolled, err
		}
		rolled += int(n)
	}
	return rolled, nil
}

// LiveCanary returns a package's active canary while its base is live.
func (s *Store) LiveCanary(ctx context.Context, accountID, name string) (agentcontext.Canary, bool, error) {
	acct, err := id(accountID)
	if err != nil {
		return agentcontext.Canary{}, false, err
	}
	row, err := s.q.LiveCanary(ctx, s.pool, sqlc.LiveCanaryParams{AccountID: acct, Name: name})
	if errors.Is(err, pgx.ErrNoRows) {
		return agentcontext.Canary{}, false, nil
	}
	if err != nil {
		return agentcontext.Canary{}, false, err
	}
	return agentcontext.Canary{ID: idString(row.ID), Version: int(row.Version), Percent: int(row.Percent)}, true, nil
}

// ResolveForRun resolves name@version for a context run: a run that a live
// package's canary assigns to its candidate gets the candidate instead of
// live. A pinned version, or a read without a run, is never reassigned.
func (s *Store) ResolveForRun(ctx context.Context, accountID, name string, version int, runKey string) (api.AgentContextResolution, error) {
	if version == 0 && runKey != "" {
		c, ok, err := s.LiveCanary(ctx, accountID, name)
		if err != nil {
			return api.AgentContextResolution{}, err
		}
		if ok && agentcontext.CanaryArm(c, runKey) {
			version = c.Version
		}
	}
	return s.Resolve(ctx, accountID, name, version)
}
