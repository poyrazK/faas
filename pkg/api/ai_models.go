package api

import (
	"context"
	"net/url"
	"regexp"
	"time"
)

// Kinds of a Gregale-supplied AI model (ADR-20261223123851).
const (
	AIModelKindChat       = "chat"
	AIModelKindEmbeddings = "embeddings"
)

var (
	aiModelSupplierName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	aiModelName         = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,127}$`)
)

// ValidAIModelSupplierName reports a name an operator can give a supplier.
func ValidAIModelSupplierName(name string) bool { return aiModelSupplierName.MatchString(name) }

// AIModelSupplier is a host whose models Gregale resells. Its key is write-only.
type AIModelSupplier struct {
	ID                       string    `json:"id"`
	Name                     string    `json:"name"`
	Origin                   string    `json:"origin"`
	KeyConfigured            bool      `json:"key_configured"`
	ResaleApproval           string    `json:"resale_approval"`
	DailyCostLimitMillicents int64     `json:"daily_cost_limit_millicents"`
	SpentTodayMillicents     int64     `json:"spent_today_millicents"`
	Enabled                  bool      `json:"enabled"`
	UpdatedAt                time.Time `json:"updated_at"`
}

// AISuppliedModel is one supplied model with its price in millicents per million tokens.
type AISuppliedModel struct {
	Name                         string    `json:"name"`
	Supplier                     string    `json:"supplier"`
	SupplierModel                string    `json:"supplier_model"`
	Kind                         string    `json:"kind"`
	OutputLimitField             string    `json:"output_limit_field"`
	InputMillicentsPerMTok       int64     `json:"input_millicents_per_mtok"`
	CachedInputMillicentsPerMTok int64     `json:"cached_input_millicents_per_mtok"`
	OutputMillicentsPerMTok      int64     `json:"output_millicents_per_mtok"`
	ContextTokens                int64     `json:"context_tokens"`
	MaxOutputTokens              int64     `json:"max_output_tokens"`
	Enabled                      bool      `json:"enabled"`
	UpdatedAt                    time.Time `json:"updated_at"`
}

// Valid reports a model the store accepts.
func (m AISuppliedModel) Valid() bool {
	const maxPrice = MaxOutboundAIPriceMillicentsPerMTok
	if !aiModelName.MatchString(m.Name) || !ValidAIModelSupplierName(m.Supplier) || m.SupplierModel == "" || len(m.SupplierModel) > 200 ||
		(m.OutputLimitField != "max_tokens" && m.OutputLimitField != "max_completion_tokens") ||
		m.InputMillicentsPerMTok < 1 || m.InputMillicentsPerMTok > maxPrice ||
		m.CachedInputMillicentsPerMTok < 0 || m.CachedInputMillicentsPerMTok > m.InputMillicentsPerMTok ||
		m.OutputMillicentsPerMTok < 0 || m.OutputMillicentsPerMTok > maxPrice ||
		m.ContextTokens < 1 || m.ContextTokens > 100_000_000 ||
		m.MaxOutputTokens < 0 || m.MaxOutputTokens > 10_000_000 {
		return false
	}
	return m.Kind == AIModelKindEmbeddings || (m.Kind == AIModelKindChat && m.OutputMillicentsPerMTok > 0 && m.MaxOutputTokens > 0)
}

// AIModelAllowances are the monthly amounts each paid plan includes.
type AIModelAllowances struct {
	HobbyMillicents int64 `json:"hobby_millicents"`
	ProMillicents   int64 `json:"pro_millicents"`
	ScaleMillicents int64 `json:"scale_millicents"`
}

// Valid reports allowances the store accepts.
func (a AIModelAllowances) Valid() bool {
	for _, v := range []int64{a.HobbyMillicents, a.ProMillicents, a.ScaleMillicents} {
		if v < 0 || v > AIModelAllowanceMaxMillicents {
			return false
		}
	}
	return true
}

// AIModelBalance is what an account can spend on Gregale-supplied models.
type AIModelBalance struct {
	CreditMillicents        int64     `json:"credit_millicents"`
	AllowanceMillicents     int64     `json:"allowance_millicents"`
	AllowanceUsedMillicents int64     `json:"allowance_used_millicents"`
	AvailableMillicents     int64     `json:"available_millicents"`
	AllowanceResetsAt       time.Time `json:"allowance_resets_at"`
}

// AIModelCreditGrant is the balance after a grant. AlreadyGranted reports a
// repeat of an earlier request, which added nothing.
type AIModelCreditGrant struct {
	AIModelBalance
	AlreadyGranted bool `json:"already_granted"`
}

// AIModelCreditEntry is one change of an account's credit.
type AIModelCreditEntry struct {
	ID               string    `json:"id"`
	Kind             string    `json:"kind"`
	AmountMillicents int64     `json:"amount_millicents"`
	Note             string    `json:"note,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// GregaleAIModel is a supplied model as a customer sees it. Prices are in
// millicents (USD 0.00001) per million tokens.
type GregaleAIModel struct {
	Name                         string `json:"name"`
	Kind                         string `json:"kind"`
	InputMillicentsPerMTok       int64  `json:"input_millicents_per_mtok"`
	CachedInputMillicentsPerMTok int64  `json:"cached_input_millicents_per_mtok"`
	OutputMillicentsPerMTok      int64  `json:"output_millicents_per_mtok"`
	ContextTokens                int64  `json:"context_tokens"`
	MaxOutputTokens              int64  `json:"max_output_tokens"`
}

// GregaleAIModelList lists the models an account can call.
type GregaleAIModelList struct {
	Items []GregaleAIModel `json:"items"`
}

// GregaleAIConnection names the account's integration for supplied models.
type GregaleAIConnection struct {
	IntegrationID string `json:"integration_id"`
}

// GregaleAICredit is what an account can spend on supplied models, the credit
// packs it can buy (whole US cents) and its newest credit changes.
type GregaleAICredit struct {
	AIModelBalance
	PackCents []int64              `json:"pack_cents"`
	Entries   []AIModelCreditEntry `json:"entries"`
}

// BuyGregaleAICreditRequest starts a hosted checkout for one credit pack.
type BuyGregaleAICreditRequest struct {
	PackCents int64 `json:"pack_cents"`
}

// GregaleAICreditCheckout is where the customer pays for the pack.
type GregaleAICreditCheckout struct {
	CheckoutURL string `json:"checkout_url"`
}

// AIModelCatalog is everything an operator configures for supplied models.
type AIModelCatalog struct {
	Suppliers  []AIModelSupplier `json:"suppliers"`
	Models     []AISuppliedModel `json:"models"`
	Allowances AIModelAllowances `json:"allowances"`
}

// PutAIModelSupplierRequest replaces a supplier. APIKey is write-only; empty
// keeps the stored key.
type PutAIModelSupplierRequest struct {
	Origin                   string `json:"origin"`
	APIKey                   string `json:"api_key,omitempty"`
	ResaleApproval           string `json:"resale_approval"`
	DailyCostLimitMillicents int64  `json:"daily_cost_limit_millicents"`
	Enabled                  bool   `json:"enabled"`
}

// GrantAIModelCreditRequest adds operator credit to an account.
type GrantAIModelCreditRequest struct {
	AmountMillicents int64  `json:"amount_millicents"`
	Note             string `json:"note"`
}

// ListGregaleAIModels lists the models Gregale supplies to the account.
func (c *Client) ListGregaleAIModels(ctx context.Context) (GregaleAIModelList, error) {
	var out GregaleAIModelList
	return out, c.do(ctx, "GET", "/v1/outbound/gregale-models", nil, &out)
}

// ConnectGregaleAIModels returns the account's integration for supplied
// models, creating it on first use.
func (c *Client) ConnectGregaleAIModels(ctx context.Context) (GregaleAIConnection, error) {
	var out GregaleAIConnection
	return out, c.do(ctx, "POST", "/v1/outbound/gregale-models/connection", nil, &out)
}

// GetGregaleAICredit reads the account's allowance and credit.
func (c *Client) GetGregaleAICredit(ctx context.Context) (GregaleAICredit, error) {
	var out GregaleAICredit
	return out, c.do(ctx, "GET", "/v1/outbound/gregale-models/credit", nil, &out)
}

// BuyGregaleAICredit starts a hosted checkout for one credit pack.
func (c *Client) BuyGregaleAICredit(ctx context.Context, packCents int64) (GregaleAICreditCheckout, error) {
	var out GregaleAICreditCheckout
	return out, c.do(ctx, "POST", "/v1/outbound/gregale-models/credit/checkouts", BuyGregaleAICreditRequest{PackCents: packCents}, &out)
}

// GetAIModelCatalog reads the suppliers, models and allowances (operator).
func (c *Client) GetAIModelCatalog(ctx context.Context) (AIModelCatalog, error) {
	var out AIModelCatalog
	return out, c.do(ctx, "GET", "/v1/admin/ai-models", nil, &out)
}

// PutAIModelSupplier creates or replaces a supplier (operator).
func (c *Client) PutAIModelSupplier(ctx context.Context, name string, req PutAIModelSupplierRequest) error {
	return c.do(ctx, "PUT", "/v1/admin/ai-models/suppliers/"+url.PathEscape(name), req, nil)
}

// PutAISuppliedModel creates or replaces a supplied model (operator).
func (c *Client) PutAISuppliedModel(ctx context.Context, model AISuppliedModel) error {
	return c.do(ctx, "PUT", "/v1/admin/ai-models/models", model, nil)
}

// PutAIModelAllowances replaces the monthly allowances (operator).
func (c *Client) PutAIModelAllowances(ctx context.Context, allowances AIModelAllowances) error {
	return c.do(ctx, "PUT", "/v1/admin/ai-models/allowances", allowances, nil)
}

// GrantAIModelCredit adds credit to an account (operator).
func (c *Client) GrantAIModelCredit(ctx context.Context, accountID string, req GrantAIModelCreditRequest) (AIModelCreditGrant, error) {
	var out AIModelCreditGrant
	return out, c.do(ctx, "POST", "/v1/admin/accounts/"+url.PathEscape(accountID)+"/ai-model-credit", req, &out)
}
