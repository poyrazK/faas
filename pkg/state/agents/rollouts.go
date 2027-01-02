// adr: 20261223120000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrNoRollout is an agent without a gradual rollout, or without one that an
// action can change.
var ErrNoRollout = errors.New("agents: no rollout")

// rolloutVersion is the version that takes the next run of an agent that has
// released released (§11). It is decided when a run is admitted, under the
// account's agent lock, so a release and a rollback of the app still need no
// write of their own.
func (s *Store) rolloutVersion(ctx context.Context, tx pgx.Tx, accountID, agentID string, released int) (versionChoice, error) {
	none := versionChoice{}
	if err := s.q.SupersedeAgentRollout(ctx, tx, sqlc.SupersedeAgentRolloutParams{AgentID: agentID, Released: int32(released)}); err != nil {
		return none, fmt.Errorf("end outdated rollout: %w", err)
	}
	took, err := s.q.TakeAgentRolloutRun(ctx, tx, agentID)
	if err == nil {
		return versionChoice{number: int(took.Version), other: int(took.Other)}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return none, fmt.Errorf("take rollout run: %w", err)
	}
	at, err := s.q.AgentRolloutPosition(ctx, tx, sqlc.AgentRolloutPositionParams{Version: int32(released), AgentID: agentID, AccountID: accountID})
	if err != nil {
		return none, fmt.Errorf("read rollout position: %w", err)
	}
	current := int(at.CurrentVersion)
	if at.FromHistory {
		// The agent ran before its versions were recorded.
		if err := s.settleVersion(ctx, tx, accountID, agentID, 0, current); err != nil {
			return none, err
		}
	}
	switch {
	case current == released:
		return versionChoice{number: released}, nil
	case at.WentBack:
		return versionChoice{number: current}, nil
	}
	settings, err := rolloutSettings(at.Rollout)
	if err != nil {
		return none, err
	}
	// The first version has nothing to go back to, and one that took all runs
	// before returns at once: that is a rollback.
	if current == 0 || at.SettledBefore || settings == nil {
		return versionChoice{number: released}, s.settleVersion(ctx, tx, accountID, agentID, current, released)
	}
	err = s.q.StartAgentRollout(ctx, tx, sqlc.StartAgentRolloutParams{AccountID: accountID, AgentID: agentID, FromVersion: int32(current),
		ToVersion: int32(released), SharePercent: int32(settings.Share), RunsWanted: int32(settings.Runs), MaxSpendIncrease: optInt(settings.MaxSpendIncrease),
		MaxScoreDrop: optInt(settings.MaxScoreDrop)})
	if err != nil {
		return none, fmt.Errorf("start rollout: %w", err)
	}
	if took, err = s.q.TakeAgentRolloutRun(ctx, tx, agentID); err != nil {
		return none, fmt.Errorf("take rollout run: %w", err)
	}
	return versionChoice{number: int(took.Version), other: int(took.Other)}, nil
}

// versionChoice is the version a run gets. While a version rolls out, other
// is the one the run did not get. A version is fixed when the caller, an
// offer or another environment chose it: a rollout does not count that run.
type versionChoice struct {
	number, other int
	fixed         bool
}

// admitChosen admits the run on the chosen version. One of a rollout's two
// versions may refuse a run the other takes, say for a delivery without a
// target or a RAM size over the plan. The run then gets the other one, so a
// refusal never stops an agent. A refusal that is not about the version comes
// back from the other too, and the first is returned.
func (s *Store) admitChosen(ctx context.Context, tx pgx.Tx, a Admission, agentID string, choice versionChoice, offer Offer) (string, error) {
	a.versionFixed = choice.fixed
	admit := func(a Admission, number int) (string, error) {
		// What a follow-up continues depends on the version.
		if err := s.followUp(ctx, tx, &a, agentID, number); err != nil {
			return "", err
		}
		return s.admitVersion(ctx, tx, a, agentID, number, offer)
	}
	id, err := admit(a, choice.number)
	if err == nil || choice.other == 0 {
		return id, err
	}
	id, otherErr := admit(a, choice.other)
	if otherErr != nil {
		return "", err
	}
	if err := s.q.MoveAgentRolloutRun(ctx, tx, sqlc.MoveAgentRolloutRunParams{Version: int32(choice.other), AgentID: agentID}); err != nil {
		return "", fmt.Errorf("move rollout run: %w", err)
	}
	return id, nil
}

// rolloutVersions are the versions rolloutVersion chooses from.
func rolloutVersions(at sqlc.AgentRolloutPositionRow, released int) ([]int, error) {
	settings, err := rolloutSettings(at.Rollout)
	if err != nil {
		return nil, err
	}
	current := int(at.CurrentVersion)
	switch {
	case current == released:
		return []int{released}, nil
	case at.WentBack:
		return []int{current}, nil
	case current == 0 || at.SettledBefore || settings == nil:
		return []int{released}, nil
	}
	return []int{released, current}, nil
}

func (s *Store) settleVersion(ctx context.Context, tx pgx.Tx, accountID, agentID string, from, to int) error {
	err := s.q.InsertSettledAgentVersion(ctx, tx, sqlc.InsertSettledAgentVersionParams{AccountID: accountID, AgentID: agentID,
		FromVersion: optInt(from), ToVersion: int32(to)})
	if err != nil {
		return fmt.Errorf("record agent version: %w", err)
	}
	return nil
}

func rolloutSettings(raw []byte) (*api.AgentRolloutSettings, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var settings api.AgentRolloutSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return nil, fmt.Errorf("decode rollout settings: %w", err)
	}
	return &settings, nil
}

// Rollout reads an agent's newest gradual rollout.
func (s *Store) Rollout(ctx context.Context, accountID, name string) (api.AgentRollout, error) {
	var out api.AgentRollout
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		_, out, err = s.latestRollout(ctx, tx, agent.ID)
		out.Agent = agent.Name
		return err
	})
	return out, err
}

// latestRollout reads the newest gradual rollout with the runs it compares:
// the ones it was decided on, or the ones so far.
func (s *Store) latestRollout(ctx context.Context, tx pgx.Tx, agentID string) (string, api.AgentRollout, error) {
	row, err := s.q.LatestAgentRollout(ctx, tx, agentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", api.AgentRollout{}, ErrNoRollout
	}
	if err != nil {
		return "", api.AgentRollout{}, fmt.Errorf("read rollout: %w", err)
	}
	out := api.AgentRollout{State: row.State, Reason: row.Reason.String, StartedAt: row.StartedAt.Time,
		Settings: api.AgentRolloutSettings{Share: int(row.SharePercent), Runs: int(row.RunsWanted), MaxSpendIncrease: int(row.MaxSpendIncrease), MaxScoreDrop: int(row.MaxScoreDrop)},
		Old:      api.AgentRolloutSide{Version: int(row.FromVersion)}, New: api.AgentRolloutSide{Version: int(row.ToVersion)}}
	if row.FinishedAt.Valid {
		out.FinishedAt = &row.FinishedAt.Time
	}
	if len(row.Evidence) > 0 {
		var sides rolloutEvidence
		if err := json.Unmarshal(row.Evidence, &sides); err != nil {
			return "", api.AgentRollout{}, fmt.Errorf("decode rollout evidence: %w", err)
		}
		out.Old, out.New = sides.Old, sides.New
		return row.ID, out, nil
	}
	differ, err := s.q.AgentVersionSetupsDiffer(ctx, tx, sqlc.AgentVersionSetupsDifferParams{AgentID: agentID, Version: row.FromVersion, OtherVersion: row.ToVersion})
	if err != nil {
		return "", api.AgentRollout{}, fmt.Errorf("compare the versions' setups: %w", err)
	}
	var setupOutcomes []string
	if differ {
		setupOutcomes = api.AgentRunSetupOutcomes()
	}
	if out.New, err = s.versionRuns(ctx, tx, agentID, out.New.Version, row.StartedAt, api.AgentRolloutRunsMax, setupOutcomes); err != nil {
		return "", api.AgentRollout{}, err
	}
	if out.Old, err = s.versionRuns(ctx, tx, agentID, out.Old.Version, pgtype.Timestamptz{}, api.AgentRolloutBaselineRuns, setupOutcomes); err != nil {
		return "", api.AgentRollout{}, err
	}
	return row.ID, out, s.rolloutScores(ctx, tx, agentID, row.StartedAt, &out)
}

// rolloutScores adds the grades of both versions' runs since the start to a
// rollout that compares them.
func (s *Store) rolloutScores(ctx context.Context, tx pgx.Tx, agentID string, since pgtype.Timestamptz, r *api.AgentRollout) error {
	if r.Settings.MaxScoreDrop == 0 {
		return nil
	}
	rows, err := s.q.AgentRolloutScores(ctx, tx, sqlc.AgentRolloutScoresParams{AgentID: agentID, FromVersion: int32(r.Old.Version),
		ToVersion: int32(r.New.Version), Since: since})
	if err != nil {
		return fmt.Errorf("read rollout scores: %w", err)
	}
	for _, row := range rows {
		side := &r.Old
		if int(row.Version) == r.New.Version {
			side = &r.New
		}
		side.Scores = append(side.Scores, api.AgentRolloutScore{Name: row.Name, Runs: int(row.Runs), Average: row.Average})
	}
	return nil
}

type rolloutEvidence struct {
	Old api.AgentRolloutSide `json:"old"`
	New api.AgentRolloutSide `json:"new"`
}

func (s *Store) versionRuns(ctx context.Context, tx pgx.Tx, agentID string, version int, since pgtype.Timestamptz, limit int, setupOutcomes []string) (api.AgentRolloutSide, error) {
	row, err := s.q.AgentVersionRunStats(ctx, tx, sqlc.AgentVersionRunStatsParams{AgentID: agentID, Version: int32(version), Since: since, MaxRows: int32(limit),
		JudgingOutcomes: api.AgentRunJudgingOutcomes(), SetupOutcomes: setupOutcomes})
	if err != nil {
		return api.AgentRolloutSide{}, fmt.Errorf("read version's runs: %w", err)
	}
	return api.AgentRolloutSide{Version: version, Finished: int(row.Finished), Failed: int(row.Failed), ModelSpendMillicents: row.SpentMillicents}, nil
}

// JudgeRollout is the state a rollout moves to, and why; running when its
// runs do not decide it yet.
func JudgeRollout(r api.AgentRollout) (state, reason string) {
	// Shares and averages are compared by cross products, so no rounding
	// decides a rollout.
	if r.New.Failed >= api.AgentRolloutFailuresMin && (r.Old.Finished == 0 || r.New.Failed*r.Old.Finished > r.Old.Failed*r.New.Finished) {
		return api.AgentRolloutReverted, api.AgentRolloutReasonFailures
	}
	if limit := int64(r.Settings.MaxSpendIncrease); limit > 0 && r.Old.ModelSpendMillicents > 0 &&
		r.New.Finished >= api.AgentRolloutSpendRunsMin && r.Old.Finished >= api.AgentRolloutSpendRunsMin &&
		r.New.ModelSpendMillicents*int64(r.Old.Finished)*100 > r.Old.ModelSpendMillicents*int64(r.New.Finished)*(100+limit) {
		return api.AgentRolloutReverted, api.AgentRolloutReasonSpend
	}
	// The small margin keeps a rounding error of the averages from deciding.
	if _, before, after, ok := api.WorstAgentRolloutDrop(r); ok && r.Settings.MaxScoreDrop > 0 &&
		(before-after)*100 > float64(r.Settings.MaxScoreDrop)+1e-6 {
		return api.AgentRolloutReverted, api.AgentRolloutReasonScore
	}
	if r.New.Finished >= r.Settings.Runs {
		return api.AgentRolloutCompleted, ""
	}
	return api.AgentRolloutRunning, ""
}

// DecidedRollout is a rollout the worker ended.
type DecidedRollout struct {
	AccountID, AgentID string
	api.AgentRollout
}

// JudgeRollouts ends the due rollouts whose runs decide them, and returns
// those. Replicas share the work; the state check lets one of them win.
func (s *Store) JudgeRollouts(ctx context.Context, wait time.Duration, limit int) ([]DecidedRollout, error) {
	due, err := s.q.ClaimDueAgentRollouts(ctx, s.pool, sqlc.ClaimDueAgentRolloutsParams{WaitSeconds: int32(wait / time.Second), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim rollouts: %w", err)
	}
	var out []DecidedRollout
	for _, d := range due {
		err := s.locked(ctx, d.AccountID, func(tx pgx.Tx) error {
			decided, err := s.judgeRollout(ctx, tx, d)
			if err == nil && decided != nil {
				out = append(out, *decided)
			}
			return err
		})
		if err != nil {
			return out, fmt.Errorf("judge rollout %s: %w", d.ID, err)
		}
	}
	return out, nil
}

func (s *Store) judgeRollout(ctx context.Context, tx pgx.Tx, d sqlc.ClaimDueAgentRolloutsRow) (*DecidedRollout, error) {
	released, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: d.AppID, Name: d.AgentName})
	if err != nil {
		return nil, fmt.Errorf("read released version: %w", err)
	}
	// Whoever released another version decided this rollout already.
	if err := s.q.SupersedeAgentRollout(ctx, tx, sqlc.SupersedeAgentRolloutParams{AgentID: d.AgentID, Released: released}); err != nil {
		return nil, fmt.Errorf("end outdated rollout: %w", err)
	}
	id, r, err := s.latestRollout(ctx, tx, d.AgentID)
	if errors.Is(err, ErrNoRollout) || err == nil && (id != d.ID || r.State != api.AgentRolloutRunning) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.Agent = d.AgentName
	if r.State, r.Reason = JudgeRollout(r); r.State == api.AgentRolloutRunning {
		return nil, nil
	}
	if r.State == api.AgentRolloutCompleted && r.Settings.MaxScoreDrop > 0 {
		// The last runs' grades may still send it back.
		if err := s.q.SettleAgentRollout(ctx, tx, id); err != nil {
			return nil, fmt.Errorf("settle rollout: %w", err)
		}
		pending, err := s.q.CountPendingAgentGradings(ctx, tx, sqlc.CountPendingAgentGradingsParams{ID: id, MaxSeconds: api.AgentScoringSettleSec})
		if err != nil {
			return nil, fmt.Errorf("count pending gradings: %w", err)
		}
		if pending > 0 {
			return nil, nil
		}
	}
	if err := s.finishRollout(ctx, tx, id, r); err != nil {
		return nil, err
	}
	return &DecidedRollout{AccountID: d.AccountID, AgentID: d.AgentID, AgentRollout: r}, nil
}

// finishRollout records the end of a running rollout with the runs it was
// decided on. Going back by itself is what a person must hear about.
func (s *Store) finishRollout(ctx context.Context, tx pgx.Tx, id string, r api.AgentRollout) error {
	evidence, err := json.Marshal(rolloutEvidence{Old: r.Old, New: r.New})
	if err != nil {
		return fmt.Errorf("encode rollout evidence: %w", err)
	}
	n, err := s.q.FinishAgentRollout(ctx, tx, sqlc.FinishAgentRolloutParams{ID: id, State: r.State, Reason: optText(r.Reason), Evidence: evidence,
		Notify: r.State == api.AgentRolloutReverted && r.Reason != api.AgentRolloutReasonPerson})
	if err != nil {
		return fmt.Errorf("finish rollout: %w", err)
	}
	if n == 0 {
		return ErrNoRollout
	}
	return nil
}

// ChangeRollout gives one of the two versions all runs, as a person asks. A
// version that went back can still be promoted while it is released.
func (s *Store) ChangeRollout(ctx context.Context, accountID, name, action string) (api.AgentRollout, error) {
	err := s.locked(ctx, accountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		id, r, err := s.latestRollout(ctx, tx, agent.ID)
		if err != nil {
			return err
		}
		released, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: agent.AppID, Name: agent.Name})
		if err != nil {
			return fmt.Errorf("read released version: %w", err)
		}
		if int(released) != r.New.Version {
			return ErrNoRollout
		}
		if r.State == api.AgentRolloutReverted && action == api.AgentRolloutPromote {
			at, err := s.q.AgentRolloutPosition(ctx, tx, sqlc.AgentRolloutPositionParams{Version: released, AgentID: agent.ID, AccountID: accountID})
			if err != nil {
				return fmt.Errorf("read rollout position: %w", err)
			}
			if !at.WentBack {
				return ErrNoRollout
			}
			if _, err := s.q.PromoteRevertedAgentRollout(ctx, tx, id); err != nil {
				return fmt.Errorf("promote agent version: %w", err)
			}
			return nil
		}
		if r.State != api.AgentRolloutRunning {
			return ErrNoRollout
		}
		r.State, r.Reason = api.AgentRolloutReverted, api.AgentRolloutReasonPerson
		if action == api.AgentRolloutPromote {
			r.State = api.AgentRolloutCompleted
		}
		return s.finishRollout(ctx, tx, id, r)
	})
	if err != nil {
		return api.AgentRollout{}, err
	}
	return s.Rollout(ctx, accountID, name)
}

// RolloutNotice is the email about a version that went back by itself.
type RolloutNotice struct {
	ID, AccountID, App string
	Attempts           int
	api.AgentRollout
}

// ClaimRolloutNotices takes notices that are due. They are due again after
// lease, so one is not lost with the process that sends it.
func (s *Store) ClaimRolloutNotices(ctx context.Context, limit int, lease time.Duration) ([]RolloutNotice, error) {
	rows, err := s.q.ClaimAgentRolloutNotices(ctx, s.pool, sqlc.ClaimAgentRolloutNoticesParams{LeaseSeconds: int32(lease / time.Second), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim rollout notices: %w", err)
	}
	out := make([]RolloutNotice, 0, len(rows))
	for _, r := range rows {
		var sides rolloutEvidence
		if err := json.Unmarshal(r.Evidence, &sides); err != nil {
			return nil, fmt.Errorf("decode rollout evidence: %w", err)
		}
		out = append(out, RolloutNotice{ID: r.ID, AccountID: r.AccountID, App: r.AppSlug, Attempts: int(r.NoticeAttempts),
			AgentRollout: api.AgentRollout{Agent: r.AgentName, State: api.AgentRolloutReverted, Reason: r.Reason.String,
				Settings: api.AgentRolloutSettings{MaxSpendIncrease: int(r.MaxSpendIncrease), MaxScoreDrop: int(r.MaxScoreDrop)}, Old: sides.Old, New: sides.New}})
	}
	return out, nil
}

// FinishRolloutNotice ends a notice that was sent, or that cannot be.
func (s *Store) FinishRolloutNotice(ctx context.Context, id string) error {
	if err := s.q.FinishAgentRolloutNotice(ctx, s.pool, id); err != nil {
		return fmt.Errorf("finish rollout notice: %w", err)
	}
	return nil
}
