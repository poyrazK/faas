package agents

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// RunRAMMB is the memory a run gets: what its version asks for, or its
// harness's default, within the plan.
func RunRAMMB(ramMB int, preset string, plan api.Plan) int {
	if ramMB == 0 {
		ramMB = api.AgentImageDefaultRAMMB
		if p, ok := agentpresets.Lookup(preset); ok {
			ramMB = p.DefaultRAMMB
		}
	}
	return min(ramMB, api.AgentRunRAMMBMax[plan.PlanIndex()])
}

// MaxRunMillicents is the most a run of the version can charge under the
// offer: its price, or its AI budget and its full memory for its whole
// timeout at usage prices. The run keeps this maximum, so a customer never
// pays more than it was shown, and a monthly limit holds.
func MaxRunMillicents(spec OfferSpec, v Version, plan api.Plan) int64 {
	if spec.PricingModel != api.AgentPricingUsage {
		return spec.PriceMillicents
	}
	budget := v.AIBudgetMillicents
	if budget == 0 {
		budget = api.AgentRunAIBudgetDefaultMillicents[plan.PlanIndex()]
	}
	if spec.ModelKey == api.AgentModelKeyCustomer {
		budget = 0
	}
	mbMillis := int64(RunRAMMB(v.RAMMB, v.Harness.Preset, plan)+api.PerVMOverheadMB) * int64(v.TimeoutSec) * 1000
	price := api.AgentUsagePrice{AIMarkupBasisPoints: spec.AIMarkupBasisPoints, ComputeMillicentsPerGBHour: spec.ComputeMillicentsPerGBHour}
	return min(price.Amount(budget, mbMillis), api.AgentOfferPriceMaxMillicents)
}

func (s *Store) maxRunMillicents(ctx context.Context, db sqlc.DBTX, accountID string, spec OfferSpec, v Version) (int64, error) {
	if spec.PricingModel != api.AgentPricingUsage {
		return spec.PriceMillicents, nil
	}
	plan, err := s.q.AgentRunAccountPlan(ctx, db, accountID)
	if err != nil {
		return 0, fmt.Errorf("read the account's plan: %w", err)
	}
	return MaxRunMillicents(spec, v, api.Plan(plan)), nil
}

// fillMaxRun sets the most a run admitted now can charge on each offer, and
// leaves it nil on one whose agent has no version to run.
func (s *Store) fillMaxRun(ctx context.Context, accountID string, offers ...*Offer) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		for _, offer := range offers {
			most, err := s.offerMaxRun(ctx, tx, accountID, *offer)
			if errors.Is(err, ErrNotReleased) || errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			offer.MaxRunMillicents = &most
		}
		return nil
	})
}

func (s *Store) offerMaxRun(ctx context.Context, tx pgx.Tx, accountID string, offer Offer) (int64, error) {
	if offer.PricingModel != api.AgentPricingUsage {
		return offer.PriceMillicents, nil
	}
	agent, err := s.activeAgent(ctx, tx, accountID, offer.AgentName)
	if err != nil {
		return 0, err
	}
	versions := []int{offer.Version}
	if offer.Version == 0 {
		if versions, err = s.runnableVersions(ctx, tx, agent, accountID); err != nil {
			return 0, err
		}
	}
	// A run may get either version of a rollout, and never costs more than
	// what was shown.
	var most int64
	for _, number := range versions {
		version, err := s.version(ctx, tx, accountID, agent.ID, number)
		if err != nil {
			return 0, err
		}
		price, err := s.maxRunMillicents(ctx, tx, accountID, offer.OfferSpec, version)
		if err != nil {
			return 0, err
		}
		most = max(most, price)
	}
	return most, nil
}
