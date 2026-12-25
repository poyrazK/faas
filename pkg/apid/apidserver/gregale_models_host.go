package apidserver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/onebox-faas/faas/pkg/apid/gregalemodels"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

// gregaleModelsHost adapts *server to gregalemodels.Host.
type gregaleModelsHost struct{ s *server }

var _ gregalemodels.Host = gregaleModelsHost{}

func (h gregaleModelsHost) SealCredential(w http.ResponseWriter, authorization string) ([]byte, bool) {
	return sealOutboundCredential(w, authorization)
}

func (h gregaleModelsHost) Audit(ctx context.Context, kind string, accountID *string, data map[string]any) {
	h.s.audit.Emit(ctx, kind, accountID, data)
}

func (h gregaleModelsHost) CreditPacks() []int64 {
	if seller, ok := h.s.billingProvider.(billing.AICreditSeller); ok {
		return seller.AICreditPacks()
	}
	return nil
}

// CreditCheckout binds the provider customer first: a paid order whose
// customer no account is bound to would be acknowledged without credit.
func (h gregaleModelsHost) CreditCheckout(ctx context.Context, acct state.Account, packCents int64) (string, error) {
	seller, ok := h.s.billingProvider.(billing.AICreditSeller)
	if !ok || !slices.Contains(seller.AICreditPacks(), packCents) {
		return "", gregalemodels.ErrNoCheckout
	}
	provider, qualified := providerIdentityName(h.s.billingProvider)
	if qualified {
		identity, err := h.s.store.BillingIdentity(ctx, acct.ID, provider)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return "", fmt.Errorf("load provider billing identity: %w", err)
		}
		acct.ProviderCustomerID = identity.CustomerID
	}
	if acct.ProviderCustomerID == "" {
		// Binding a customer clears a stored subscription ID, so it is only
		// for an account that has neither.
		if acct.StripeSubscriptionItem != "" {
			return "", errors.New("account has a subscription without a billing customer")
		}
		bound, err := h.s.bindProviderCustomer(ctx, acct, provider, qualified)
		if err != nil {
			return "", err
		}
		acct = bound
	}
	return seller.CreateAICreditCheckout(ctx, acct, packCents)
}
