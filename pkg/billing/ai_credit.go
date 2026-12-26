package billing

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state"
)

// AICreditSeller is a provider that sells one-time credit packs for the AI
// models Gregale supplies. Its webhooks set Event.AICreditPackCents.
type AICreditSeller interface {
	// AICreditPacks lists the packs on sale in US cents, smallest first.
	AICreditPacks() []int64
	// CreateAICreditCheckout starts a hosted checkout for one pack. acct must
	// carry the provider's customer ID, or the payment could not be matched.
	CreateAICreditCheckout(ctx context.Context, acct state.Account, packCents int64) (url string, err error)
}
