package polar

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
)

var _ billing.AICreditSeller = (*Provider)(nil)

// Checkout metadata keys Polar copies to the order. The pack size keeps an
// order recognizable after its product leaves the configuration.
const (
	metadataAccountID = "faas_account_id"
	metadataPackCents = "faas_ai_credit_cents"
)

const aiCreditPackMaxCents = api.AIModelCreditGrantMaxMillicents / api.MillicentsPerCent

// parseAICreditPacks reads "1000=<product>,5000=<product>": a pack's price in
// US cents and the one-time Polar product that sells it. The price is also
// the credit it buys.
func parseAICreditPacks(value string, plans map[api.Plan]string) (map[int64]string, error) {
	packs := map[int64]string{}
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		amount, product, _ := strings.Cut(item, "=")
		cents, err := strconv.ParseInt(strings.TrimSpace(amount), 10, 64)
		product = strings.TrimSpace(product)
		if err != nil || cents < 1 || cents > aiCreditPackMaxCents || product == "" {
			return nil, fmt.Errorf("polar: ai_credit_packs entry %q must be <cents>=<product id>", item)
		}
		if _, repeated := packs[cents]; repeated {
			return nil, fmt.Errorf("polar: ai_credit_packs lists %d cents twice", cents)
		}
		for _, used := range packs {
			if used == product {
				return nil, fmt.Errorf("polar: ai_credit_packs lists product %q twice", product)
			}
		}
		for _, plan := range plans {
			if plan == product {
				return nil, fmt.Errorf("polar: ai_credit_packs product %q is a plan product", product)
			}
		}
		packs[cents] = product
	}
	return packs, nil
}

// orderAICreditPack is the pack an order bought in US cents, or 0. What the
// checkout sold decides; the product only covers an order without it.
func (p *Provider) orderAICreditPack(data map[string]any) int64 {
	if cents, err := strconv.ParseInt(nestedString(data, "metadata", metadataPackCents), 10, 64); err == nil && cents > 0 && cents <= aiCreditPackMaxCents {
		return cents
	}
	return p.aiCreditPack(firstString(data, "product_id", nestedString(data, "product", "id")))
}

func (p *Provider) aiCreditPack(productID string) int64 {
	if p == nil || productID == "" {
		return 0
	}
	for cents, product := range p.aiCreditPacks {
		if product == productID {
			return cents
		}
	}
	return 0
}

// AICreditPacks implements billing.AICreditSeller.
func (p *Provider) AICreditPacks() []int64 {
	packs := make([]int64, 0, len(p.aiCreditPacks))
	for cents := range p.aiCreditPacks {
		packs = append(packs, cents)
	}
	slices.Sort(packs)
	return packs
}

// CreateAICreditCheckout implements billing.AICreditSeller. Discount codes are
// off: a pack's credit does not depend on what was paid for it.
func (p *Provider) CreateAICreditCheckout(ctx context.Context, acct state.Account, packCents int64) (string, error) {
	productID := p.aiCreditPacks[packCents]
	if productID == "" {
		return "", fmt.Errorf("polar: no AI credit pack of %d cents", packCents)
	}
	if acct.ID == "" || acct.ProviderCustomerID == "" {
		return "", errors.New("polar: AI credit checkout requires an account with a customer id")
	}
	body := map[string]any{
		"products":             []string{productID},
		"customer_id":          acct.ProviderCustomerID,
		"allow_discount_codes": false,
		"metadata":             map[string]any{metadataAccountID: acct.ID, metadataPackCents: strconv.FormatInt(packCents, 10)},
	}
	if p.successURL != "" {
		body["success_url"] = p.successURL
	}
	if p.returnURL != "" {
		body["return_url"] = p.returnURL
	}
	var checkout checkoutResponse
	if err := p.doJSON(ctx, http.MethodPost, "/v1/checkouts", body, &checkout, "faas-ai-credit-"+uuid.NewString()); err != nil {
		return "", fmt.Errorf("polar: create AI credit checkout account=%s: %w", acct.ID, err)
	}
	if checkout.URL == "" {
		return "", fmt.Errorf("polar: AI credit checkout returned an empty url for account=%s", acct.ID)
	}
	return checkout.URL, nil
}

// validateAICreditPacks checks that each pack is a one-time product with one
// fixed price equal to the credit it buys.
func (p *Provider) validateAICreditPacks(ctx context.Context) error {
	for cents, productID := range p.aiCreditPacks {
		var product catalogProduct
		if err := p.doJSON(ctx, http.MethodGet, "/v1/products/"+url.PathEscape(productID), nil, &product, ""); err != nil {
			return fmt.Errorf("polar: validate AI credit pack %d: %w", cents, err)
		}
		if product.ID != productID || product.IsArchived || product.IsRecurring {
			return fmt.Errorf("polar: AI credit pack %d product %q must be an active one-time product", cents, productID)
		}
		active := 0
		for _, price := range product.Prices {
			if price.IsArchived {
				continue
			}
			active++
			if price.AmountType != "fixed" || price.PriceCurrency != api.BillingCurrencyLower || price.PriceAmount != cents {
				return fmt.Errorf("polar: AI credit pack product %q must cost %s %d cents", productID, api.BillingCurrency, cents)
			}
		}
		if active != 1 {
			return fmt.Errorf("polar: AI credit pack product %q needs exactly one active price", productID)
		}
	}
	return nil
}
