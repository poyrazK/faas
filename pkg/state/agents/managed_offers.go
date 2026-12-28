package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Offers an app's gregale.yaml sets (ADR-20261222164500 amendment 9). The
// block is part of the agent version a deployment pins, and the released
// version's block is the agent's offer: a release or a rollback changes both.

// checkDeployedOffer refuses a deployment whose offer its release could not
// apply.
func (s *Store) checkDeployedOffer(ctx context.Context, tx pgx.Tx, accountID, agentID string, offer *OfferSpec, number int) error {
	if offer == nil {
		return nil
	}
	version, err := s.version(ctx, tx, accountID, agentID, number)
	if err != nil {
		return err
	}
	return s.offerable(ctx, tx, accountID, agentID, *offer, version)
}

// checkDeployedOfferCount refuses a deployment that adds offers past the
// account's limit: its release could not apply them.
func (s *Store) checkDeployedOfferCount(ctx context.Context, tx pgx.Tx, t DeployTarget, declared []DeployedAgent) error {
	var offered []string
	for _, d := range declared {
		if d.Spec.Offer != nil {
			offered = append(offered, d.Name)
		}
	}
	if len(offered) == 0 {
		return nil
	}
	n, err := s.q.CountOffersAfterDeploy(ctx, tx, sqlc.CountOffersAfterDeployParams{AccountID: t.AccountID, AppID: t.AppID, Offered: offered})
	if err != nil {
		return fmt.Errorf("count agent offers: %w", err)
	}
	if total := int(n.Others) + len(offered); int(n.Active) < len(offered) && total > t.MaxOffers {
		return &LimitError{Limit: "AgentOffersPerAccount", Max: t.MaxOffers, Observed: total}
	}
	return nil
}

// offerEditable refuses an API change to an offer that gregale.yaml sets.
// With its app gone, nothing sets it any more.
func (s *Store) offerEditable(ctx context.Context, tx pgx.Tx, accountID string, agent Agent) error {
	current, active, err := s.offer(ctx, tx, accountID, agent.ID)
	if errors.Is(err, ErrOfferNotFound) || err == nil && (!active || current.ManagedVersion == 0) {
		return nil
	}
	if err != nil {
		return err
	}
	app, err := s.managingApp(ctx, tx, accountID, agent)
	if err != nil || app == "" {
		return err
	}
	return &ManagedError{Agent: agent.Name, App: app}
}

// StaleOffer is an agent whose app released another offer than the one its
// customers see. A nil Offer withdraws it.
type StaleOffer struct {
	AccountID, Agent string
	Version          int
	Offer            *OfferSpec
}

// StaleOffers lists up to limit of them after the first skip.
func (s *Store) StaleOffers(ctx context.Context, limit, skip int) ([]StaleOffer, error) {
	rows, err := s.q.ListStaleManagedOffers(ctx, s.pool, sqlc.ListStaleManagedOffersParams{MaxRows: int32(limit), Skip: int32(skip)})
	if err != nil {
		return nil, fmt.Errorf("list released offers: %w", err)
	}
	out := make([]StaleOffer, 0, len(rows))
	for _, r := range rows {
		stale := StaleOffer{AccountID: r.AccountID, Agent: r.Name, Version: int(r.Version)}
		if len(r.Offer) > 0 {
			stale.Offer = &OfferSpec{}
			if err := json.Unmarshal(r.Offer, stale.Offer); err != nil {
				return nil, fmt.Errorf("decode the offer of %s: %w", r.Name, err)
			}
		}
		out = append(out, stale)
	}
	return out, nil
}

// ApplyReleasedOffer makes the released version's block the agent's offer. It
// reports false when another release came in between, or another host was
// first.
func (s *Store) ApplyReleasedOffer(ctx context.Context, stale StaleOffer, maxOffers int) (Offer, bool, error) {
	var offer Offer
	applied := false
	err := s.locked(ctx, stale.AccountID, func(tx pgx.Tx) error {
		agent, err := s.activeAgent(ctx, tx, stale.AccountID, stale.Agent)
		if err != nil || agent.AppID == "" {
			return err
		}
		released, err := s.q.ReleasedAgentVersion(ctx, tx, sqlc.ReleasedAgentVersionParams{AppID: agent.AppID, Name: agent.Name})
		if err != nil {
			return fmt.Errorf("read released version: %w", err)
		}
		if int(released) != stale.Version {
			return nil
		}
		current, active, err := s.offer(ctx, tx, stale.AccountID, agent.ID)
		if err != nil && !errors.Is(err, ErrOfferNotFound) {
			return err
		}
		if stale.Offer != nil {
			if active && current.ManagedVersion == stale.Version {
				return nil
			}
			offer, _, err = s.putOffer(ctx, tx, stale.AccountID, agent, *stale.Offer, maxOffers, stale.Version)
			applied = err == nil
			return err
		}
		if !active || current.ManagedVersion == 0 {
			return nil
		}
		if _, err := s.q.WithdrawAgentOffer(ctx, tx, sqlc.WithdrawAgentOfferParams{AgentID: agent.ID, AccountID: stale.AccountID}); err != nil {
			return fmt.Errorf("withdraw agent offer: %w", err)
		}
		offer, applied = current, true
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return Offer{}, false, nil
	}
	return offer, applied && err == nil, err
}
