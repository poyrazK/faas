package market

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/market"
	"github.com/onebox-faas/faas/pkg/state/market/sqlc"
)

// An agent listing sells one skill of an agent. Its buyers' agents hand work
// off to it as they do to any other account's agent; the handoff itself is
// the paid call and lends it its ID.

// checkSkill refuses a skill that other accounts could not hand work to, or
// that another listing sells. The publisher row is locked, so two listings
// cannot claim one skill together.
func (s *Store) checkSkill(ctx context.Context, tx pgx.Tx, appID string, p Publication) error {
	offered, err := s.q.AgentOffersSkill(ctx, tx, sqlc.AgentOffersSkillParams{AppID: appID, Skill: p.Skill})
	if err != nil {
		return fmt.Errorf("read agent skill: %w", err)
	}
	if !offered.Bool {
		return ErrSkill
	}
	sold, err := s.q.SoldSkills(ctx, tx, sqlc.SoldSkillsParams{AppID: appID})
	if err != nil {
		return fmt.Errorf("read sold skills: %w", err)
	}
	for _, l := range sold {
		if l.Skill == p.Skill && l.Name != p.Name {
			return ErrSkill
		}
	}
	return nil
}

// allowAgent lets the organization's agents hand work to the agent, unless
// they already may.
func (s *Store) allowAgent(ctx context.Context, tx pgx.Tx, subscriptionID, appID, accountID, orgID, by string) error {
	listing, err := s.q.AgentListingFor(ctx, tx, sqlc.AgentListingForParams{AppID: appID, AccountID: accountID})
	if err != nil {
		return missing(err, "find agent listing")
	}
	allowance, err := s.q.InsertServiceAllowance(ctx, tx, sqlc.InsertServiceAllowanceParams{AccountID: accountID, OrgID: orgID, ListingID: listing, CreatedBy: text(by)})
	if errors.Is(err, pgx.ErrNoRows) {
		allowance, err = s.q.SharedServiceAllowance(ctx, tx, sqlc.SharedServiceAllowanceParams{OrgID: orgID, ListingID: listing})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("allow agent: %w", err)
	}
	if err := s.q.SetSubscriptionAllowance(ctx, tx, sqlc.SetSubscriptionAllowanceParams{ID: subscriptionID, AllowanceID: allowance}); err != nil {
		return fmt.Errorf("record agent allowance: %w", err)
	}
	return nil
}

// ErrSkillRequired means the agent sells some skills, so a handoff has to
// name one.
var ErrSkillRequired = errors.New("market: name the skill")

// HandoffTerms returns the terms of a handoff to another account's agent,
// or nil if the skill is not sold here. ErrNotFound means the organization
// has not enabled the service, or it takes no calls. A caller without an
// organization passes none.
func (s *Store) HandoffTerms(ctx context.Context, tx pgx.Tx, orgID, appID, skill string, now time.Time) (*Terms, error) {
	sold, err := s.q.SoldSkills(ctx, tx, sqlc.SoldSkillsParams{AppID: appID, OrgID: orgID})
	if err != nil {
		return nil, fmt.Errorf("read sold skills: %w", err)
	}
	if len(sold) == 0 {
		return nil, nil
	}
	if skill == "" {
		return nil, ErrSkillRequired
	}
	i := slices.IndexFunc(sold, func(l sqlc.SoldSkillsRow) bool { return l.Skill == skill })
	if i < 0 {
		return nil, nil
	}
	if orgID == "" {
		return nil, ErrNotFound
	}
	t, err := s.terms(ctx, tx, orgID, sold[i].ID, now)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ReserveHandoff reserves the handoff's price in the transaction that
// creates it, until some time after the handoff expires.
func (s *Store) ReserveHandoff(ctx context.Context, tx pgx.Tx, handoffID string, t Terms, now, expires time.Time) error {
	return s.reserve(ctx, tx, handoffID, t, "", now, expires.Sub(now)+api.MarketJobGrace)
}

func (s *Store) settleHandoffs(ctx context.Context, callID string, now time.Time, limit int) (int, error) {
	ended, err := s.q.FinishedHandoffs(ctx, s.pool, sqlc.FinishedHandoffsParams{CallID: callID, MaxCalls: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("list finished market handoffs: %w", err)
	}
	settled := 0
	for _, h := range ended {
		res := Result{Outcome: market.Failed}
		if h.State == "completed" {
			res.Outcome = market.Succeeded
		}
		switch _, err := s.Settle(ctx, h.ID, res, now); {
		case err == nil:
			settled++
		case !errors.Is(err, ErrNotOpen):
			return settled, err
		}
	}
	return settled, nil
}

// MissionCost is what a mission spent on one agent's sold skills.
type MissionCost struct {
	App        string
	Millicents int64
}

// MissionSpend returns what the mission's account paid or reserved here.
func (s *Store) MissionSpend(ctx context.Context, db sqlc.DBTX, missionID string) ([]MissionCost, error) {
	rows, err := s.q.MissionSpend(ctx, db, missionID)
	if err != nil {
		return nil, fmt.Errorf("read mission market spend: %w", err)
	}
	out := make([]MissionCost, len(rows))
	for i, r := range rows {
		out[i] = MissionCost{App: r.App, Millicents: r.Millicents}
	}
	return out, nil
}
