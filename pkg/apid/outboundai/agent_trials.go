package outboundai

import (
	"context"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/agenttrial"
	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/outbound"
	"github.com/onebox-faas/faas/pkg/state"
)

type TrialStore interface {
	Prepare(context.Context, string, string, agenttrial.Request, agenttrial.Price) (agenttrial.Job, error)
	Read(context.Context, string, string, string, agenttrial.Price) (agenttrial.Job, error)
}

func (s *Service) trials(r *http.Request, a state.Account) bool {
	return s.Trials != nil && s.TrialsEnabled != nil && s.TrialsEnabled(a) && s.contentReadable(r)
}

// gregaleSupplied reports the integration for Gregale's own models, which the
// customer's price list does not price.
func (s *Service) gregaleSupplied(ctx context.Context, account, id string) (bool, error) {
	bindings, ok := s.Host.Store().(state.OutboundBindingStore)
	if !ok {
		return false, nil
	}
	offers, err := bindings.ListOutboundIntegrationOffers(ctx, account)
	return slices.ContainsFunc(offers, func(o state.OutboundIntegrationOffer) bool {
		return o.ID == id && o.CredentialSource == outbound.CredentialSourceGregale
	}), err
}

func (s *Service) AgentTrials(w http.ResponseWriter, r *http.Request, a state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.CanRollout(a) || !s.trials(r, a) {
		httpkit.NotFound(w, "Not found")
		return
	}
	app, ok := s.Host.LoadApp(w, r, a, r.PathValue("slug"))
	if !ok {
		return
	}
	price := func(ctx context.Context, account string, t *agenttrial.Target) error {
		store, ok := s.Host.Store().(state.OutboundAIStore)
		if !ok {
			return aitasks.ErrConflict
		}
		if supplied, err := s.gregaleSupplied(ctx, account, t.Integration); err != nil {
			return err
		} else if supplied {
			return aitasks.ErrInvalid
		}
		prices, err := store.GetOutboundAIPrices(ctx, account, t.Integration)
		if err != nil {
			return err
		}
		return outbound.QuoteAgentTrial(t, prices.Entries)
	}
	if r.Method == http.MethodGet {
		job, err := s.Trials.Read(r.Context(), a.ID, app.ID, r.PathValue("trial"), price)
		writeTask(w, 200, job, err)
		return
	}
	var req agenttrial.Request
	if httpkit.DecodeJSONSized(r, &req, 4096) != nil || !req.Valid() {
		writeTask(w, 0, nil, aitasks.ErrInvalid)
		return
	}
	job, err := s.Trials.Prepare(r.Context(), a.ID, app.ID, req, price)
	code := http.StatusOK
	if req.Quote != "" {
		code = http.StatusAccepted
	}
	writeTask(w, code, job, err)
}
