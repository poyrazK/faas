package agentoffers

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Offers an app's gregale.yaml sets (ADR-20261222164500 amendment 9). A
// deploy checks the block; once the deployment is live, this makes it the
// agent's offer.

// ManagedStore finds and applies the released blocks.
type ManagedStore interface {
	StaleOffers(ctx context.Context, limit, skip int) ([]agentstore.StaleOffer, error)
	ApplyReleasedOffer(ctx context.Context, stale agentstore.StaleOffer, maxOffers int) (agentstore.Offer, bool, error)
}

const managedBatch = 50

// DeployedOffer checks the offer block of agent, one of the agents a
// deployment declares. deployed holds the block of each, nil for one without.
func (s *Service) DeployedOffer(ctx context.Context, acct state.Account, agent string, deployed map[string]*api.AgentOfferRequest) (agentstore.OfferSpec, *api.Problem) {
	body := deployed[agent]
	if body == nil {
		return agentstore.OfferSpec{}, api.ErrValidation("the agent has no offer block")
	}
	if !s.Host.OffersOn(acct) {
		return agentstore.OfferSpec{}, api.ErrValidation("offer is not available on this account yet; remove the block")
	}
	spec, prob := OfferSpec(*body)
	if prob != nil {
		return spec, prob
	}
	store := s.Host.Offers()
	if store == nil {
		return spec, api.ErrCapacity("the agent API is unavailable on this control-plane host")
	}
	_, prob = s.checkOfferConnections(ctx, store, acct, agent, body.Connections, deployed)
	return spec, prob
}

// ApplyReleasedOffers gives every agent the offer its app released, and
// returns how many it changed. Any number of hosts may call it at once.
func (s *Service) ApplyReleasedOffers(ctx context.Context) int {
	store, applied := s.Host.Offers(), 0
	// skip passes over the ones that failed; the others leave the list.
	for skip := 0; store != nil && ctx.Err() == nil; {
		stale, err := store.StaleOffers(ctx, managedBatch, skip)
		if err != nil {
			s.Host.Log().Warn("agent offers: list released offers", "err", err)
			break
		}
		for _, o := range stale {
			if s.applyReleased(ctx, store, o) {
				applied++
			} else {
				skip++
			}
		}
		if len(stale) < managedBatch {
			break
		}
	}
	return applied
}

func (s *Service) applyReleased(ctx context.Context, store Store, stale agentstore.StaleOffer) bool {
	acct, err := s.Host.AccountByID(ctx, stale.AccountID)
	if err != nil {
		s.Host.Log().Warn("agent offers: read account", "account_id", stale.AccountID, "err", err)
		return false
	}
	// An offer can always be withdrawn.
	if stale.Offer != nil && (!acct.Active() || !s.Host.OffersOn(acct)) {
		return false
	}
	offer, changed, err := store.ApplyReleasedOffer(ctx, stale, api.AgentOffersPerAccount[acct.Plan.PlanIndex()])
	if err != nil {
		s.Host.Log().Warn("agent offers: apply a released offer", "account_id", stale.AccountID, "agent", stale.Agent, "version", stale.Version, "err", err)
		return false
	}
	if !changed {
		return false
	}
	event := "agent_offer.saved"
	if stale.Offer == nil {
		event = "agent_offer.withdrawn"
	}
	s.Host.Audit(ctx, event, stale.AccountID, map[string]any{"agent": stale.Agent, "agent_id": offer.AgentID, "revision": offer.Revision, "version": stale.Version, "by": "gregale.yaml"})
	return true
}
