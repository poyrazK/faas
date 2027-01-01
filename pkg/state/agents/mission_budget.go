package agents

// ADR-20261218143724 slice 1c. A mission's cost is what Gregale can
// attribute to its work: Run model spend and VM time, sandbox session VM
// time and Run task and pipeline compute, each priced at the overage rate
// (ADR-20261107192333), plus AI gateway calls a member thread tagged with
// the mission's usage tag. The callback worker records the total on the
// mission; once it reaches the budget, new work waits for a person to raise
// the budget or cancel the mission. Work already running continues.
import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// MissionBudgetReached is the refusal code of new work in a mission whose
// recorded spend reached its budget.
const MissionBudgetReached = "mission_budget_reached"

// Sources of mission cost.
const (
	MissionCostRunModel    = "run_model"
	MissionCostRunCompute  = "run_compute"
	MissionCostSandbox     = "sandbox"
	MissionCostTask        = "task"
	MissionCostPipeline    = "pipeline"
	MissionCostModelTagged = "model_tagged"
	// MissionCostOtherAccount is the price of handoffs to paid skills of
	// agents in other accounts (slice 3c): reserved while open, charged
	// once completed.
	MissionCostOtherAccount = "other_account"
	// MissionCostReported is what agents say their tasks cost outside
	// Gregale (ADR-20261225073835 §6). App names the participant.
	MissionCostReported = "reported"
)

// ErrMissionBudget refuses a budget out of range, or a change that does not raise it.
var ErrMissionBudget = errors.New("invalid mission budget")

// MissionCost is one agent app's cost from one source. App is empty for
// tagged model calls, which name only the mission.
type MissionCost struct {
	App        string `json:"app,omitempty"`
	Source     string `json:"source"`
	Millicents int64  `json:"millicents"`
}

// MissionAITag is the AI gateway usage tag whose calls count toward the
// mission (X-Gregale-AI-Tags).
func MissionAITag(missionID string) string {
	return api.AgentMissionAITagKey + "=" + missionID
}

func (s *Store) missionCosts(ctx context.Context, db sqlc.DBTX, id, account pgtype.UUID, created time.Time) ([]MissionCost, int64, error) {
	since := created.UTC()
	rows, err := s.q.AgentMissionSpend(ctx, db, sqlc.AgentMissionSpendParams{MissionID: id, AccountID: account,
		Tag: MissionAITag(id.String()), Since: pgtype.Date{Time: time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC), Valid: true}})
	if err != nil {
		return nil, 0, fmt.Errorf("mission spend: %w", err)
	}
	out := make([]MissionCost, 0, len(rows))
	var total int64
	for _, r := range rows {
		c := saturatingAdd(r.Millicents, api.SandboxUsageEstimateMillicents(r.MbMs, api.OverageMillicentsPerGBHour))
		out = append(out, MissionCost{App: r.App, Source: r.Source, Millicents: c})
		total = saturatingAdd(total, c)
	}
	reported, err := s.q.AgentMissionReportedCosts(ctx, db, id)
	if err != nil {
		return nil, 0, fmt.Errorf("mission reported cost: %w", err)
	}
	for _, r := range reported {
		if r.Millicents > 0 {
			out = append(out, MissionCost{App: r.Participant, Source: MissionCostReported, Millicents: r.Millicents})
			total = saturatingAdd(total, r.Millicents)
		}
	}
	return out, total, nil
}

func saturatingAdd(a, b int64) int64 {
	if a > 0 && b > 0 && a > (1<<63-1)-b {
		return 1<<63 - 1
	}
	return a + b
}

// refreshMissionSpend records the spend of open missions checked longest
// ago, and marks the budget reached once the spend reaches it.
func (s *Store) refreshMissionSpend(ctx context.Context, now time.Time) error {
	due, err := s.q.DueAgentMissionSpend(ctx, s.pool, sqlc.DueAgentMissionSpendParams{
		CheckedBefore: eventTime(now.Add(-api.AgentMissionSpendRefreshSeconds * time.Second)), MaxRows: api.AgentMissionSpendBatch})
	if err != nil {
		return fmt.Errorf("due mission spend: %w", err)
	}
	for _, d := range due {
		if err := s.recordMissionSpend(ctx, d.ID, now); err != nil {
			return err
		}
	}
	return nil
}

// missionPriceMillicents is what paid handoffs to other accounts commit
// the mission to now. It is added live, not recorded: spent_millicents
// stays the attributed compute and model cost.
func (s *Store) missionPriceMillicents(ctx context.Context, db sqlc.DBTX, id pgtype.UUID, now time.Time) (int64, error) {
	cents, err := s.q.AgentMissionPriceCents(ctx, db, sqlc.AgentMissionPriceCentsParams{MissionID: id, AsOf: eventTime(now)})
	if err != nil {
		return 0, err
	}
	total := cents * api.MillicentsPerCent
	sold, err := s.market.MissionSpend(ctx, db, id.String())
	for _, c := range sold {
		total = saturatingAdd(total, c.Millicents)
	}
	return total, err
}

// recordMissionSpend adds up the costs under the mission's lock, so a cost
// reported meanwhile is counted and never overwritten.
func (s *Store) recordMissionSpend(ctx context.Context, id pgtype.UUID, now time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := s.q.LockAgentMission(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, total, err := s.missionCosts(ctx, tx, id, before.AccountID, before.CreatedAt.Time)
		if err != nil {
			return err
		}
		priced, err := s.missionPriceMillicents(ctx, tx, id, now)
		if err != nil {
			return err
		}
		committed := saturatingAdd(total, priced)
		after, err := s.q.RecordAgentMissionSpend(ctx, tx, sqlc.RecordAgentMissionSpendParams{ID: id, SpentMillicents: total,
			CommittedMillicents: committed, AsOf: eventTime(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // closed meanwhile
		}
		if err != nil || before.BudgetReachedAt.Valid || !after.BudgetReachedAt.Valid {
			return err
		}
		return s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: id, At: eventTime(now),
			Kind: "budget_reached", App: after.RootApp, ThreadID: missionRow(after, now).RootThread,
			Ref: fmt.Sprintf("%d/%d cents", committed/api.MillicentsPerCent, after.BudgetCents)})
	})
}

// AccountMissionCosts reads one of the account's missions with its cost per
// agent app and source, worked out now.
func (s *Store) AccountMissionCosts(ctx context.Context, accountID, id string, now time.Time) (MissionView, []MissionCost, int64, error) {
	m, err := s.accountMission(ctx, s.pool, accountID, id)
	if err != nil {
		return MissionView{}, nil, 0, err
	}
	v, err := s.missionView(ctx, s.pool, m, sqlc.AgentMissionThread{}, now)
	if err != nil {
		return MissionView{}, nil, 0, err
	}
	costs, total, err := s.missionCosts(ctx, s.pool, m.ID, m.AccountID, m.CreatedAt.Time)
	if err != nil {
		return v, nil, 0, err
	}
	lines, err := s.q.AgentMissionPriceLines(ctx, s.pool, sqlc.AgentMissionPriceLinesParams{MissionID: m.ID, AsOf: eventTime(now)})
	for _, l := range lines {
		c := l.Cents * api.MillicentsPerCent
		costs = append(costs, MissionCost{App: l.App, Source: MissionCostOtherAccount, Millicents: c})
		total = saturatingAdd(total, c)
	}
	if err != nil {
		return v, costs, total, err
	}
	sold, err := s.market.MissionSpend(ctx, s.pool, m.ID.String())
	for _, c := range sold {
		costs = append(costs, MissionCost{App: c.App, Source: MissionCostOtherAccount, Millicents: c.Millicents})
		total = saturatingAdd(total, c.Millicents)
	}
	return v, costs, total, err
}

// RaiseAccountMissionBudget raises one of the account's open missions'
// budget as its owner. New work resumes when the recorded spend is below
// the new budget.
func (s *Store) RaiseAccountMissionBudget(ctx context.Context, accountID, id string, cents int64, now time.Time) (MissionView, error) {
	if cents < 1 || cents > api.AgentMissionMaxBudgetCents {
		return MissionView{}, fmt.Errorf("%w: budget_cents must be between 1 and %d", ErrMissionBudget, api.AgentMissionMaxBudgetCents)
	}
	var out MissionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAgentHandoffs(ctx, tx, accountID); err != nil {
			return err
		}
		m, err := s.q.LockAccountAgentMission(ctx, tx, sqlc.LockAccountAgentMissionParams{ID: eventID(id), AccountID: eventID(accountID)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if missionRow(m, now).State != MissionOpen {
			return ErrMissionClosed
		}
		if cents <= m.BudgetCents {
			return fmt.Errorf("%w: the budget is %d cents; set more than that", ErrMissionBudget, m.BudgetCents)
		}
		raised, err := s.q.SetAgentMissionBudget(ctx, tx, sqlc.SetAgentMissionBudgetParams{ID: m.ID, BudgetCents: cents})
		if err != nil {
			return err
		}
		if err := s.q.InsertAgentMissionEvent(ctx, tx, sqlc.InsertAgentMissionEventParams{MissionID: m.ID, At: eventTime(now),
			Kind: "budget_raised", App: m.RootApp, ThreadID: missionRow(m, now).RootThread, Ref: fmt.Sprintf("%d->%d cents", m.BudgetCents, cents)}); err != nil {
			return err
		}
		out, err = s.missionView(ctx, tx, raised, sqlc.AgentMissionThread{}, now)
		return err
	})
	return out, err
}
