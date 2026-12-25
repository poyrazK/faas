// Package gregalemodels is apid's surface for the AI models Gregale supplies
// (ADR-20261223123851): a customer's model list, connection
// and credit, and the operator's suppliers, models, allowances and grants.
// apidserver keeps the route table, authentication and the ai_gateway gate.
package gregalemodels

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/aimodels"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is the model catalog and the wallets (pkg/aimodels).
type Store interface {
	Suppliers(ctx context.Context) ([]aimodels.Supplier, error)
	PutSupplier(ctx context.Context, update aimodels.SupplierUpdate) error
	Models(ctx context.Context, onlyServed bool) ([]aimodels.Model, error)
	PutModel(ctx context.Context, model aimodels.Model) error
	Allowances(ctx context.Context) (aimodels.Allowances, error)
	SetAllowances(ctx context.Context, allowances aimodels.Allowances) error
	Balance(ctx context.Context, accountID string) (aimodels.Balance, error)
	Entries(ctx context.Context, accountID string, limit int) ([]aimodels.Entry, error)
	Connect(ctx context.Context, accountID string, maxIntegrations int) (string, error)
	Grant(ctx context.Context, accountID, requestID string, amount int64, note string) (bool, error)
	Purchase(ctx context.Context, accountID, provider, orderID string, amount, paidCents int64) error
	Refund(ctx context.Context, provider, orderID, refundID string, refundedCents int64) (bool, error)
}

// ErrNoCheckout reports that credit cannot be bought: no billing provider
// sells packs, or none of that size.
var ErrNoCheckout = errors.New("AI model credit cannot be bought here")

// Host is what the surface needs from apid.
type Host interface {
	// SealCredential seals a supplier key for outboundd only. On failure it
	// has already written the problem and returns false.
	SealCredential(w http.ResponseWriter, authorization string) ([]byte, bool)
	Audit(ctx context.Context, kind string, accountID *string, data map[string]any)
	// CreditPacks lists the packs on sale in US cents.
	CreditPacks() []int64
	// CreditCheckout starts a hosted checkout for one pack.
	CreditCheckout(ctx context.Context, acct state.Account, packCents int64) (string, error)
}

// Service serves the routes.
type Service struct {
	// Store is nil without a database; every route then answers 404.
	Store Store
	Host  Host
	// Enabled is the gregale_models flag.
	Enabled func(state.Account) bool
}

func problem(w http.ResponseWriter, status int, code, detail string) {
	api.WriteProblem(w, api.NewProblem(status, code, http.StatusText(status), detail))
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, aimodels.ErrInvalid):
		problem(w, http.StatusBadRequest, api.CodeValidation, "A field is missing or out of range. Enabling a supplier needs a key and a resale approval.")
	case errors.Is(err, aimodels.ErrNotFound):
		httpkit.NotFound(w, "account, supplier or model not found")
	case errors.Is(err, aimodels.ErrConflict):
		problem(w, http.StatusConflict, api.CodeConflict, "The change conflicts with the stored value. A supplier's new origin needs a new key.")
	case errors.Is(err, aimodels.ErrLimit):
		problem(w, http.StatusTooManyRequests, "outbound_integration_limit", "The account has reached its outbound integration limit")
	default:
		problem(w, http.StatusServiceUnavailable, "gregale_models_unavailable", "Gregale models are temporarily unavailable")
	}
}

func (s *Service) customer(w http.ResponseWriter, acct state.Account) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.Store == nil || s.Enabled == nil || !s.Enabled(acct) {
		httpkit.NotFound(w, "Not found")
		return false
	}
	return true
}

func (s *Service) operator(w http.ResponseWriter) bool {
	w.Header().Set("Cache-Control", "no-store")
	if s.Store == nil {
		httpkit.NotFound(w, "Not found")
		return false
	}
	return true
}

// ListModels is GET /v1/outbound/gregale-models.
func (s *Service) ListModels(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.customer(w, acct) {
		return
	}
	models, err := s.Store.Models(r.Context(), true)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := api.GregaleAIModelList{Items: make([]api.GregaleAIModel, 0, len(models))}
	for _, m := range models {
		out.Items = append(out.Items, api.GregaleAIModel{Name: m.Name, Kind: m.Kind, InputMillicentsPerMTok: m.InputMillicentsPerMTok,
			CachedInputMillicentsPerMTok: m.CachedInputMillicentsPerMTok, OutputMillicentsPerMTok: m.OutputMillicentsPerMTok,
			ContextTokens: m.ContextTokens, MaxOutputTokens: m.MaxOutputTokens})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Connect is POST /v1/outbound/gregale-models/connection.
func (s *Service) Connect(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.customer(w, acct) {
		return
	}
	id, err := s.Store.Connect(r.Context(), acct.ID, state.MaxCustomerOutboundIntegrations)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.GregaleAIConnection{IntegrationID: id})
}

// GetCredit is GET /v1/outbound/gregale-models/credit.
func (s *Service) GetCredit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.customer(w, acct) {
		return
	}
	balance, err := s.Store.Balance(r.Context(), acct.ID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	entries, err := s.Store.Entries(r.Context(), acct.ID, api.AIModelCreditEntriesListed)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	out := api.GregaleAICredit{AIModelBalance: balance, PackCents: s.Host.CreditPacks(), Entries: entries}
	if out.PackCents == nil {
		out.PackCents = []int64{}
	}
	if out.Entries == nil {
		out.Entries = []api.AIModelCreditEntry{}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// BuyCredit is POST /v1/outbound/gregale-models/credit/checkouts. Credit
// arrives when the provider reports the order paid.
func (s *Service) BuyCredit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.customer(w, acct) {
		return
	}
	var req api.BuyGregaleAICreditRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AIModelRequestMaxBytes) {
		return
	}
	checkout, err := s.Host.CreditCheckout(r.Context(), acct, req.PackCents)
	switch {
	case errors.Is(err, ErrNoCheckout):
		problem(w, http.StatusBadRequest, "gregale_model_credit_pack_unavailable", "No credit pack of that size is on sale. GET /v1/outbound/gregale-models/credit lists pack_cents.")
	case err != nil:
		problem(w, http.StatusServiceUnavailable, "gregale_models_unavailable", "The checkout could not be started. Try again shortly.")
	default:
		httpkit.WriteJSON(w, http.StatusCreated, api.GregaleAICreditCheckout{CheckoutURL: checkout})
	}
}

// Catalog is GET /v1/admin/ai-models.
func (s *Service) Catalog(w http.ResponseWriter, r *http.Request, _ state.Account) {
	if !s.operator(w) {
		return
	}
	var out api.AIModelCatalog
	var err error
	if out.Suppliers, err = s.Store.Suppliers(r.Context()); err == nil {
		if out.Models, err = s.Store.Models(r.Context(), false); err == nil {
			out.Allowances, err = s.Store.Allowances(r.Context())
		}
	}
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if out.Suppliers == nil {
		out.Suppliers = []api.AIModelSupplier{}
	}
	if out.Models == nil {
		out.Models = []api.AISuppliedModel{}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PutSupplier is PUT /v1/admin/ai-models/suppliers/{supplier}.
func (s *Service) PutSupplier(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.operator(w) {
		return
	}
	var req api.PutAIModelSupplierRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AIModelRequestMaxBytes) {
		return
	}
	update := aimodels.SupplierUpdate{Name: r.PathValue("supplier"), Origin: strings.TrimRight(req.Origin, "/"),
		ResaleApproval: strings.TrimSpace(req.ResaleApproval), DailyCostLimitMillicents: req.DailyCostLimitMillicents, Enabled: req.Enabled}
	if !update.Valid() {
		writeStoreError(w, aimodels.ErrInvalid)
		return
	}
	if key := strings.TrimSpace(req.APIKey); key != "" {
		sealed, ok := s.Host.SealCredential(w, "Bearer "+strings.TrimPrefix(key, "Bearer "))
		if !ok {
			return
		}
		update.SealedKey = sealed
	}
	if err := s.Store.PutSupplier(r.Context(), update); err != nil {
		writeStoreError(w, err)
		return
	}
	s.Host.Audit(r.Context(), "ai_model.supplier_saved", nil, map[string]any{"actor": acct.ID, "supplier": update.Name,
		"origin": update.Origin, "enabled": update.Enabled, "key_changed": update.SealedKey != nil,
		"resale_approval": update.ResaleApproval, "daily_cost_limit_millicents": update.DailyCostLimitMillicents})
	w.WriteHeader(http.StatusNoContent)
}

// PutModel is PUT /v1/admin/ai-models/models.
func (s *Service) PutModel(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.operator(w) {
		return
	}
	var model api.AISuppliedModel
	if !httpkit.DecodeJSONLimit(w, r, &model, api.AIModelRequestMaxBytes) {
		return
	}
	if err := s.Store.PutModel(r.Context(), model); err != nil {
		writeStoreError(w, err)
		return
	}
	s.Host.Audit(r.Context(), "ai_model.model_saved", nil, map[string]any{"actor": acct.ID, "model": model.Name, "supplier": model.Supplier,
		"input_millicents_per_mtok": model.InputMillicentsPerMTok, "output_millicents_per_mtok": model.OutputMillicentsPerMTok, "enabled": model.Enabled})
	w.WriteHeader(http.StatusNoContent)
}

// PutAllowances is PUT /v1/admin/ai-models/allowances.
func (s *Service) PutAllowances(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.operator(w) {
		return
	}
	var allowances api.AIModelAllowances
	if !httpkit.DecodeJSONLimit(w, r, &allowances, api.AIModelRequestMaxBytes) {
		return
	}
	if err := s.Store.SetAllowances(r.Context(), allowances); err != nil {
		writeStoreError(w, err)
		return
	}
	s.Host.Audit(r.Context(), "ai_model.allowances_saved", nil, map[string]any{"actor": acct.ID, "hobby_millicents": allowances.HobbyMillicents,
		"pro_millicents": allowances.ProMillicents, "scale_millicents": allowances.ScaleMillicents})
	w.WriteHeader(http.StatusNoContent)
}

// GrantCredit is POST /v1/admin/accounts/{id}/ai-model-credit. The
// Idempotency-Key keys the ledger row, so a retry never grants twice and
// says so; the route skips the generic response replay, which could not.
func (s *Service) GrantCredit(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.operator(w) {
		return
	}
	target := r.PathValue("id")
	if _, err := uuid.Parse(target); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, "Account ID must be a UUID")
		return
	}
	var req api.GrantAIModelCreditRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AIModelRequestMaxBytes) {
		return
	}
	note := strings.TrimSpace(req.Note)
	if len(note) < 3 {
		problem(w, http.StatusBadRequest, api.CodeValidation, "note must be 3 to 500 characters")
		return
	}
	if _, err := s.Store.Balance(r.Context(), target); err != nil {
		writeStoreError(w, err)
		return
	}
	added, err := s.Store.Grant(r.Context(), target, r.Header.Get("Idempotency-Key"), req.AmountMillicents, note)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if added {
		s.Host.Audit(r.Context(), "ai_model.credit_granted", &target, map[string]any{"actor": acct.ID, "amount_millicents": req.AmountMillicents, "note": note})
	}
	balance, err := s.Store.Balance(r.Context(), target)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AIModelCreditGrant{AIModelBalance: balance, AlreadyGranted: !added})
}

// ApplyBillingEvent moves credit for a verified provider event. done reports
// a pack payment, which must not reach subscription handling. A refund goes
// on to the ordinary refund records. An error leaves the delivery retryable;
// replays change nothing. accountID is the account of the event's customer,
// credited when the order names none; it is empty when no account has that customer.
func (s *Service) ApplyBillingEvent(ctx context.Context, provider, accountID string, ev billing.Event) (done bool, err error) {
	switch {
	case ev.AICreditPackCents > 0:
		if ev.Type != billing.EventPaymentSucceeded {
			return true, nil
		}
		if s.Store == nil {
			return true, errors.New("AI model credit store is unavailable")
		}
		if _, err := uuid.Parse(ev.AICreditAccountID); err == nil {
			accountID = ev.AICreditAccountID
		}
		kind := "ai_model.credit_purchased"
		err := aimodels.ErrInvalid // no account to credit
		if accountID != "" {
			err = s.Store.Purchase(ctx, accountID, provider, ev.ChargeID, ev.AICreditPackCents*api.MillicentsPerCent, ev.AmountCents)
		}
		if errors.Is(err, aimodels.ErrConflict) || errors.Is(err, aimodels.ErrInvalid) {
			// The account is gone or the order is malformed: a redelivery
			// cannot succeed, and repeated failures make the provider disable
			// the endpoint. An operator refunds it from this record.
			kind, err = aimodels.EventPurchaseUnmatched, nil
		}
		if err != nil {
			return true, err
		}
		s.Host.Audit(ctx, kind, nil, map[string]any{"account_id": accountID, "provider": provider, "order_id": ev.ChargeID, "pack_cents": ev.AICreditPackCents})
		return true, nil
	case ev.Type == billing.EventRefundProcessed && ev.RefundStatus == "succeeded" && ev.ProviderRefundID != "" && ev.ChargeID != "" && ev.AmountCents > 0 && s.Store != nil:
		_, err := s.Store.Refund(ctx, provider, ev.ChargeID, ev.ProviderRefundID, ev.AmountCents)
		return false, err
	}
	return false, nil
}
